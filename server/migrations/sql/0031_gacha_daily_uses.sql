-- One counter per character and cost tier, reset at the game's noon boundary.
CREATE TABLE IF NOT EXISTS gacha_daily_uses (
    character_id INTEGER NOT NULL REFERENCES characters(id) ON DELETE CASCADE,
    entry_id INTEGER NOT NULL REFERENCES gacha_entries(id) ON DELETE CASCADE,
    period_start TIMESTAMPTZ NOT NULL,
    uses INTEGER NOT NULL,
    PRIMARY KEY (character_id, entry_id)
);
