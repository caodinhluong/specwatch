//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/config"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
)

type session struct {
	User struct {
		ID   string `json:"id"`
		Role string `json:"role"`
	} `json:"user"`
	Access  string `json:"accessToken"`
	Refresh string `json:"refreshToken"`
}

// authPost calls an endpoint of the sign-in group. ip is what the reverse proxy in front reports.
func (e *testEnv) authPost(t *testing.T, path, ip string, body any) (int, http.Header, []byte) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, e.httpSrv.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-For", ip)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, out
}

func (e *testEnv) refresh(t *testing.T, token string) (int, session) {
	t.Helper()
	code, _, raw := e.authPost(t, "/v1/auth/refresh", "198.51.100.1", map[string]string{"refreshToken": token})
	var s session
	_ = json.Unmarshal(raw, &s)
	return code, s
}

func (e *testEnv) status(t *testing.T, method, path, token string, body any) int {
	t.Helper()
	resp, _ := e.doJSON(t, method, path, token, "", body)
	return resp.StatusCode
}

// invite creates an account and returns its id and the token of its one-time link.
func (e *testEnv) invite(t *testing.T, role string) (id, email, link string) {
	t.Helper()
	email = fmt.Sprintf("%s-%d@example.com", role, time.Now().UnixNano())
	resp, raw := e.doJSON(t, http.MethodPost, "/v1/users", e.ownerTok, "", map[string]string{"email": email, "name": "Test User", "role": role})
	var out struct {
		User struct{ ID, Status string } `json:"user"`
		Link struct{ Token string }      `json:"passwordLink"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != 201 || out.User.Status != "invited" || out.Link.Token == "" {
		t.Fatalf("invite: %d %s", resp.StatusCode, raw)
	}
	t.Cleanup(func() {
		_, _ = e.srv.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", out.User.ID)
	})
	return out.User.ID, email, out.Link.Token
}

func (e *testEnv) setPassword(t *testing.T, link, password string) (int, session) {
	t.Helper()
	code, _, raw := e.authPost(t, "/v1/auth/set-password", fmt.Sprintf("2001:db8:%x::1", time.Now().UnixNano()%65536), map[string]string{"token": link, "password": password})
	var s session
	_ = json.Unmarshal(raw, &s)
	return code, s
}

func (e *testEnv) newUser(t *testing.T, role string) session {
	t.Helper()
	_, _, link := e.invite(t, role)
	code, s := e.setPassword(t, link, testPassword)
	if code != 200 {
		t.Fatalf("set password: %d", code)
	}
	return s
}

// holdUsers locks user rows the way a concurrent request does. The returned function runs one more statement in
// the same transaction, if any, and commits.
func (e *testEnv) holdUsers(t *testing.T, where string) func(sql string) {
	t.Helper()
	ctx := context.Background()
	tx, err := e.srv.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, "SELECT 1 FROM users WHERE "+where+" ORDER BY id FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	return func(sql string) {
		if sql != "" {
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// waitForLocks returns once n statements like the pattern wait for a lock.
func (e *testEnv) waitForLocks(t *testing.T, n int, pattern string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting int
		if err := e.srv.Pool.QueryRow(context.Background(), `
			SELECT COUNT(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE $1`, pattern).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d statements wait for a lock", waiting, n)
		}
	}
}

func behindProxy() envOpt { return withCfg(func(c *config.Config) { c.TrustedProxyHops = 1 }) }

func TestIntegrationRefreshTokensRotateAndReuseEndsTheSession(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	ctx := context.Background()
	first := env.newUser(t, "viewer")

	// Several tabs refresh with the same token at once: none of them may be signed out.
	codes := make(chan int, 8)
	for i := 0; i < cap(codes); i++ {
		go func() {
			code, _ := env.refresh(t, first.Refresh)
			codes <- code
		}()
	}
	for i := 0; i < cap(codes); i++ {
		if code := <-codes; code != 200 {
			t.Fatalf("concurrent refresh: %d", code)
		}
	}
	code, second := env.refresh(t, first.Refresh)
	if code != 200 {
		t.Fatalf("refresh within the grace period: %d", code)
	}
	code, third := env.refresh(t, second.Refresh)
	if code != 200 || env.status(t, "GET", "/v1/auth/me", third.Access, nil) != 200 {
		t.Fatalf("second rotation: %d", code)
	}
	// The access token is not a refresh token, nor the other way round.
	if code, _ := env.refresh(t, third.Access); code != 401 {
		t.Fatalf("an access token was accepted for refreshing: %d", code)
	}
	if code := env.status(t, "GET", "/v1/auth/me", third.Refresh, nil); code != 401 {
		t.Fatalf("a refresh token was accepted as access token: %d", code)
	}

	// Later, somebody presents a copy of a token that has been used.
	if _, err := env.srv.Pool.Exec(ctx, "UPDATE sessions SET rotated_at = NOW() - INTERVAL '1 minute' WHERE user_id = $1", first.User.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := env.refresh(t, second.Refresh); code != 401 {
		t.Fatalf("a used refresh token was accepted: %d", code)
	}
	if code, _ := env.refresh(t, third.Refresh); code != 401 {
		t.Fatalf("the session survived the reuse of an old token: %d", code)
	}
	if code := env.status(t, "GET", "/v1/auth/me", third.Access, nil); code != 401 {
		t.Fatalf("the access token survived the reuse of an old token: %d", code)
	}
	var n int
	if err := env.srv.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM audit_logs WHERE action = 'session.token_reused' AND target_id = $1", first.User.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit entries for the reuse: %d %v", n, err)
	}
}

func TestIntegrationSessionsEndAtOnce(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	id, email, link := env.invite(t, "admin")
	_, laptop := env.setPassword(t, link, testPassword)
	login := func(password string) (int, session) {
		code, _, raw := env.authPost(t, "/v1/auth/login", "198.51.100.7", map[string]string{"email": strings.ToUpper(email), "password": password})
		var s session
		_ = json.Unmarshal(raw, &s)
		return code, s
	}
	_, phone := login(testPassword)

	// Signing out ends one session, not the other.
	if code := env.status(t, "POST", "/v1/auth/logout", phone.Access, nil); code != 200 {
		t.Fatalf("logout: %d", code)
	}
	if a, b := env.status(t, "GET", "/v1/auth/me", phone.Access, nil), env.status(t, "GET", "/v1/auth/me", laptop.Access, nil); a != 401 || b != 200 {
		t.Fatalf("after logout: phone %d, laptop %d", a, b)
	}
	if code, _ := env.refresh(t, phone.Refresh); code != 401 {
		t.Fatalf("refresh after logout: %d", code)
	}

	// Changing the password needs the current one and signs out every other browser.
	_, phone = login(testPassword)
	change := func(current, next string) int {
		return env.status(t, "POST", "/v1/auth/password", laptop.Access, map[string]string{"currentPassword": current, "newPassword": next})
	}
	const newPassword = "another-long-password"
	if a, b := change("wrong-password", newPassword), change(testPassword, "short"); a != 403 || b != 400 {
		t.Fatalf("wrong current password: %d, short new password: %d", a, b)
	}
	if code := change(testPassword, newPassword); code != 200 {
		t.Fatalf("change password: %d", code)
	}
	if a, b := env.status(t, "GET", "/v1/auth/me", phone.Access, nil), env.status(t, "GET", "/v1/auth/me", laptop.Access, nil); a != 401 || b != 200 {
		t.Fatalf("after the password change: phone %d, laptop %d", a, b)
	}
	if code, _ := login(testPassword); code != 401 {
		t.Fatalf("the old password still works: %d", code)
	}

	// A new role counts from the next request on, with the token the user already has.
	if code := env.status(t, "GET", "/v1/audit-logs", laptop.Access, nil); code != 200 {
		t.Fatalf("admin reads the audit trail: %d", code)
	}
	if code := env.status(t, "PATCH", "/v1/users/"+id, env.ownerTok, map[string]any{"role": "viewer"}); code != 200 {
		t.Fatalf("change role: %d", code)
	}
	if code := env.status(t, "GET", "/v1/audit-logs", laptop.Access, nil); code != 403 {
		t.Fatalf("the old role is still in force: %d", code)
	}

	// Disabling an account closes its live stream, its sessions and the way back in.
	req, _ := http.NewRequest(http.MethodGet, env.httpSrv.URL+"/v1/events/stream", nil)
	req.Header.Set("Authorization", "Bearer "+laptop.Access)
	stream, err := env.client.Do(req)
	if err != nil || stream.StatusCode != 200 {
		t.Fatalf("stream: %v", err)
	}
	defer stream.Body.Close()
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, stream.Body)
		close(closed)
	}()
	if code := env.status(t, "PATCH", "/v1/users/"+id, env.ownerTok, map[string]any{"disabled": true}); code != 200 {
		t.Fatalf("disable: %d", code)
	}
	if code := env.status(t, "GET", "/v1/auth/me", laptop.Access, nil); code != 401 {
		t.Fatalf("a disabled user is still signed in: %d", code)
	}
	if code, _ := login(newPassword); code != 401 {
		t.Fatalf("a disabled user signed in: %d", code)
	}
	if code := env.status(t, "POST", "/v1/users/"+id+"/password-link", env.ownerTok, nil); code != 409 {
		t.Fatalf("password link for a disabled account: %d", code)
	}
	select {
	case <-closed:
	case <-time.After(15 * time.Second):
		t.Fatal("the live stream of a disabled user stayed open")
	}
	if code := env.status(t, "PATCH", "/v1/users/"+id, env.ownerTok, map[string]any{"disabled": false}); code != 200 {
		t.Fatalf("enable: %d", code)
	}
	if code := env.status(t, "GET", "/v1/auth/me", laptop.Access, nil); code != 401 {
		t.Fatalf("enabling an account must not revive its old sessions: %d", code)
	}
	if code, _ := login(newPassword); code != 200 {
		t.Fatalf("sign in after the account was enabled again: %d", code)
	}
}

func TestIntegrationPasswordLinksWorkOnce(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	ctx := context.Background()
	id, email, link := env.invite(t, "reviewer")

	for _, password := range []string{"", testPassword} {
		if code, _, _ := env.authPost(t, "/v1/auth/login", "198.51.100.9", map[string]string{"email": email, "password": password}); code != 401 {
			t.Fatalf("an invited user signed in without having chosen a password: %d", code)
		}
	}
	if code, _ := env.setPassword(t, link, "too-short"); code != 400 {
		t.Fatalf("short password: %d", code)
	}
	codes := make(chan int, 5)
	for i := 0; i < cap(codes); i++ {
		go func() {
			code, _ := env.setPassword(t, link, testPassword)
			codes <- code
		}()
	}
	count := map[int]int{}
	for i := 0; i < cap(codes); i++ {
		count[<-codes]++
	}
	if count[200] != 1 || count[400] != 4 {
		t.Fatalf("one link redeemed five times at once: %v", count)
	}

	// Resetting: a second link replaces the first, and using it ends the sessions opened with the old password.
	_, _, raw := env.authPost(t, "/v1/auth/login", "198.51.100.9", map[string]string{"email": email, "password": testPassword})
	var old session
	_ = json.Unmarshal(raw, &old)
	newLink := func() string {
		resp, raw := env.doJSON(t, http.MethodPost, "/v1/users/"+id+"/password-link", env.ownerTok, "", nil)
		var out struct {
			Link struct{ Token string } `json:"passwordLink"`
		}
		_ = json.Unmarshal(raw, &out)
		if resp.StatusCode != 201 {
			t.Fatalf("password link: %d %s", resp.StatusCode, raw)
		}
		return out.Link.Token
	}
	replaced, current := newLink(), newLink()
	if code, _ := env.setPassword(t, replaced, testPassword); code != 400 {
		t.Fatalf("a replaced link still works: %d", code)
	}
	if code := env.status(t, "GET", "/v1/auth/me", old.Access, nil); code != 200 {
		t.Fatalf("creating a link must not sign the user out: %d", code)
	}
	if code, s := env.setPassword(t, current, "a-brand-new-password"); code != 200 || s.User.Role != "reviewer" {
		t.Fatalf("reset: %d %+v", code, s)
	}
	if code := env.status(t, "GET", "/v1/auth/me", old.Access, nil); code != 401 {
		t.Fatalf("a session opened with the old password survived the reset: %d", code)
	}

	expired := newLink()
	if _, err := env.srv.Pool.Exec(ctx, "UPDATE password_links SET expires_at = NOW() - INTERVAL '1 second' WHERE user_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if code, _ := env.setPassword(t, expired, testPassword); code != 400 {
		t.Fatalf("an expired link still works: %d", code)
	}
}

func TestIntegrationOnlyOwnersManageAccountsAndOneAlwaysRemains(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	ctx := context.Background()
	admin := env.newUser(t, "admin")
	for name, tok := range map[string]string{"viewer": env.viewTok, "reviewer": env.revTok, "admin": admin.Access} {
		if a, b := env.status(t, "GET", "/v1/users", tok, nil), env.status(t, "PATCH", "/v1/users/"+admin.User.ID, tok, map[string]any{"role": "owner"}); a != 403 || b != 403 {
			t.Fatalf("%s: list %d, promote %d", name, a, b)
		}
	}
	for name, body := range map[string]map[string]string{
		"role":  {"email": "x@example.com", "name": "Xy", "role": "root"},
		"email": {"email": "Eve <eve@example.com>", "name": "Eve", "role": "viewer"},
	} {
		if code := env.status(t, "POST", "/v1/users", env.ownerTok, body); code != 400 {
			t.Fatalf("invalid %s: %d", name, code)
		}
	}
	if code := env.status(t, "POST", "/v1/users", env.ownerTok, map[string]string{"email": "owner@specwatch.dev", "name": "Copy", "role": "viewer"}); code != 409 {
		t.Fatalf("duplicate email: %d", code)
	}

	if _, err := env.srv.Pool.Exec(ctx, "UPDATE users SET role = 'admin' WHERE role = 'owner' AND email <> 'owner@specwatch.dev'"); err != nil {
		t.Fatal(err)
	}
	var ownerID string
	if err := env.srv.Pool.QueryRow(ctx, "SELECT id FROM users WHERE email = 'owner@specwatch.dev'").Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	_, _, link := env.invite(t, "owner") // has not accepted yet, so does not count
	for _, body := range []map[string]any{{"role": "admin"}, {"disabled": true}} {
		if code := env.status(t, "PATCH", "/v1/users/"+ownerID, env.ownerTok, body); code != 409 {
			t.Fatalf("the last owner was removed with %v: %d", body, code)
		}
	}

	// Two owners demote each other at the same moment.
	_, second := env.setPassword(t, link, testPassword)
	release := env.holdUsers(t, "role = 'owner'")
	codes := make(chan int, 2)
	go func() {
		codes <- env.status(t, "PATCH", "/v1/users/"+second.User.ID, env.ownerTok, map[string]any{"role": "viewer"})
	}()
	go func() {
		codes <- env.status(t, "PATCH", "/v1/users/"+ownerID, second.Access, map[string]any{"role": "viewer"})
	}()
	env.waitForLocks(t, 2, "%role = 'owner' AND disabled_at IS NULL%FOR UPDATE%")
	release("")
	a, b := <-codes, <-codes
	var owners int
	if err := env.srv.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM users WHERE role = 'owner' AND disabled_at IS NULL").Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 1 || (a == 200) == (b == 200) {
		t.Fatalf("answers %d and %d, %d owners left", a, b, owners)
	}
}

func TestIntegrationSignInIsRateLimited(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	_, email, _ := env.invite(t, "viewer")
	attempt := func(ip, email string) (int, http.Header) {
		code, h, _ := env.authPost(t, "/v1/auth/login", ip, map[string]string{"email": email, "password": "a-wrong-password"})
		return code, h
	}
	for i := 1; i <= 10; i++ {
		if code, _ := attempt("203.0.113.1", fmt.Sprintf("guess-%d@example.com", i)); code != 401 {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	code, header := attempt("203.0.113.1", email)
	if code != 429 || header.Get("Retry-After") == "" {
		t.Fatalf("attempt 11 from one address: %d, Retry-After %q", code, header.Get("Retry-After"))
	}
	if code, _, _ := env.authPost(t, "/v1/auth/set-password", "203.0.113.1", map[string]string{"token": "x", "password": testPassword}); code != 429 {
		t.Fatalf("guessing links must share the limit: %d", code)
	}
	if code, _ := attempt("203.0.113.2", email); code != 401 {
		t.Fatalf("another address must not be affected: %d", code)
	}
	// One account attacked from many addresses.
	for i := 2; i <= 30; i++ {
		if code, _ := attempt(fmt.Sprintf("203.0.114.%d", i), email); code != 401 {
			t.Fatalf("attempt %d on one account: %d", i, code)
		}
	}
	if code, _ := attempt("203.0.115.1", email); code != 429 {
		t.Fatalf("attempt 31 on one account: %d", code)
	}
}

func TestIntegrationAResetWinsOverRequestsWithTheOldPassword(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	id, email, link := env.invite(t, "viewer")
	_, s := env.setPassword(t, link, testPassword)
	for name, tc := range map[string]struct {
		waiting string
		request func() int
		want    int
	}{
		"login": {"%SET last_login_at%", func() int {
			code, _, _ := env.authPost(t, "/v1/auth/login", "198.51.100.20", map[string]string{"email": email, "password": testPassword})
			return code
		}, 401},
		"change": {"%UPDATE users SET password_hash%", func() int {
			return env.status(t, "POST", "/v1/auth/password", s.Access, map[string]string{"currentPassword": testPassword, "newPassword": "chosen-by-a-thief"})
		}, 403},
	} {
		// The old password has been verified; before the request goes on, the password is reset.
		release := env.holdUsers(t, "id = '"+id+"'")
		done := make(chan int, 1)
		go func() { done <- tc.request() }()
		env.waitForLocks(t, 1, tc.waiting)
		var before string
		if err := env.srv.Pool.QueryRow(context.Background(), "SELECT password_hash FROM users WHERE id = $1", id).Scan(&before); err != nil {
			t.Fatal(err)
		}
		release("UPDATE users SET password_hash = 'reset' WHERE id = '" + id + "'")
		if code := <-done; code != tc.want {
			t.Fatalf("%s with the old password during a reset: %d, want %d", name, code, tc.want)
		}
		if _, err := env.srv.Pool.Exec(context.Background(), "UPDATE users SET password_hash = $2 WHERE id = $1", id, before); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIntegrationAnOwnerWhoLosesTheRoleMidRequestIsRefused(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	leaving := env.newUser(t, "owner")
	victim, _, _ := env.invite(t, "viewer")
	email := fmt.Sprintf("late-%d@example.com", time.Now().UnixNano())
	for name, request := range map[string]func() int{
		"update": func() int {
			return env.status(t, "PATCH", "/v1/users/"+victim, leaving.Access, map[string]any{"role": "owner"})
		},
		"invite": func() int {
			return env.status(t, "POST", "/v1/users", leaving.Access, map[string]string{"email": email, "name": "Late", "role": "owner"})
		},
		"link": func() int {
			return env.status(t, "POST", "/v1/users/"+victim+"/password-link", leaving.Access, nil)
		},
	} {
		release := env.holdUsers(t, "id = '"+leaving.User.ID+"'")
		done := make(chan int, 1)
		go func() { done <- request() }()
		env.waitForLocks(t, 1, "%role = 'owner' AND disabled_at IS NULL%FOR UPDATE%")
		release("UPDATE users SET role = 'viewer' WHERE id = '" + leaving.User.ID + "'")
		if code := <-done; code != 403 {
			t.Fatalf("%s: %d, want 403", name, code)
		}
		if _, err := env.srv.Pool.Exec(context.Background(), "UPDATE users SET role = 'owner' WHERE id = $1", leaving.User.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIntegrationLeavingDemoModeRetiresDemoAccounts(t *testing.T) {
	env := setupIntegrationEnv(t, behindProxy())
	ctx := context.Background()
	if _, err := demo.RetireDemoUsers(ctx, env.srv.Pool); err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{"owner": env.ownerTok, "reviewer": env.revTok, "viewer": env.viewTok} {
		if code := env.status(t, "GET", "/v1/auth/me", tok, nil); code != 401 {
			t.Fatalf("the demo %s is still signed in: %d", name, code)
		}
	}
	login := map[string]string{"email": "owner@specwatch.dev", "password": testPassword}
	if code, _, _ := env.authPost(t, "/v1/auth/login", "198.51.100.30", login); code != 401 {
		t.Fatalf("the demo owner can sign in after demo mode was turned off: %d", code)
	}
	// Turning demo mode on again brings them back.
	if err := demo.SeedDemoUsers(ctx, env.srv.Pool, testPassword); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := env.authPost(t, "/v1/auth/login", "198.51.100.30", login); code != 200 {
		t.Fatalf("demo owner after seeding again: %d", code)
	}
}
