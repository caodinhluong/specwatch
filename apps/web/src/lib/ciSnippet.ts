/** The shell step a pipeline runs: start a run, wait for it, save the JUnit report, fail unless it passed. */
export const CI_SCRIPT = `set -euo pipefail
api() { curl -fsS -H "Authorization: Bearer $SPECWATCH_TOKEN" "$@"; }

body=$(jq -n --arg sha "$GITHUB_SHA" --arg branch "\${GITHUB_HEAD_REF:-$GITHUB_REF_NAME}" '{gitSha: $sha, gitBranch: $branch}')
run=$(api -X POST -H "Content-Type: application/json" -d "$body" "$SPECWATCH_URL/v1/ci/runs" | jq -r .runId)
echo "SpecWatch run $run"

while :; do
  result=$(api --retry 5 "$SPECWATCH_URL/v1/ci/runs/$run?wait=50")
  if [ "$(jq -r .finished <<< "$result")" = true ]; then break; fi
done

api --retry 5 -o specwatch-junit.xml "$SPECWATCH_URL/v1/ci/runs/$run/junit.xml"
jq . <<< "$result"
[ "$(jq -r .status <<< "$result")" = passed ]`;

export function buildWorkflow(apiBase: string): string {
  const script = CI_SCRIPT.split('\n')
    .map((line) => (line ? `          ${line}` : ''))
    .join('\n');
  return `# .github/workflows/visual-regression.yml
name: Visual regression
on: pull_request
jobs:
  specwatch:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    steps:
      - name: Run SpecWatch and wait for the result
        env:
          SPECWATCH_URL: ${apiBase}
          SPECWATCH_TOKEN: \${{ secrets.SPECWATCH_TOKEN }}
        run: |
${script}
      - uses: actions/upload-artifact@v4
        if: always()
        with:
          name: specwatch-junit
          path: specwatch-junit.xml
          if-no-files-found: ignore`;
}
