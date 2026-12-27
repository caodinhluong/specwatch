-- Absolute limit next to the percentage one: one changed digit is about fifty pixels, which no percentage of a
-- whole page can express. 0 switches the limit off. Existing suites start without it, new ones start strict.
ALTER TABLE suites ADD COLUMN max_diff_pixels INTEGER NOT NULL DEFAULT 0 CHECK (max_diff_pixels >= 0);
ALTER TABLE suites ALTER COLUMN max_diff_pixels SET DEFAULT 5;
