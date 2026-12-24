package channelserver

import (
	"database/sql"
	"errors"
	"time"
)

// GuildKill represents a kill log entry for guild hunt data.
type GuildKill struct {
	ID      uint32 `db:"id"`
	Monster uint32 `db:"monster"`
}

// GetPendingHunt returns the pending (unacquired) hunt for a character, or nil if none.
func (r *GuildRepository) GetPendingHunt(charID uint32) (*TreasureHunt, error) {
	hunt := &TreasureHunt{}
	err := r.db.QueryRowx(
		`SELECT id, host_id, destination, level, start, hunt_data FROM guild_hunts WHERE host_id=$1 AND acquired=FALSE
          AND EXISTS (SELECT 1 FROM guild_characters gc WHERE gc.character_id=$1 AND gc.guild_id=guild_hunts.guild_id)`,
		charID).StructScan(hunt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return hunt, nil
}

// ListGuildHunts returns acquired level-2 hunts for a guild, with hunter counts and claim status.
func (r *GuildRepository) ListGuildHunts(guildID, charID uint32) ([]*TreasureHunt, error) {
	rows, err := r.db.Queryx(`SELECT gh.id, gh.host_id, gh.destination, gh.level, gh.start, gh.collected, gh.hunt_data,
		(SELECT COUNT(*) FROM guild_characters gc WHERE gc.treasure_hunt = gh.id AND gc.character_id <> $1) AS hunters,
		CASE
			WHEN ghc.character_id IS NOT NULL THEN true
			ELSE false
		END AS claimed
		FROM guild_hunts gh
		LEFT JOIN guild_hunts_claimed ghc ON gh.id = ghc.hunt_id AND ghc.character_id = $1
		WHERE gh.guild_id=$2 AND gh.level=2 AND gh.acquired=TRUE
	`, charID, guildID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var hunts []*TreasureHunt
	for rows.Next() {
		hunt := &TreasureHunt{}
		if err := rows.StructScan(hunt); err != nil {
			continue
		}
		hunts = append(hunts, hunt)
	}
	return hunts, nil
}

// CreateHunt inserts a new guild treasure hunt.
func (r *GuildRepository) CreateHunt(guildID, hostID, destination, level uint32, huntData []byte, catsUsed string) error {
	_, err := r.db.Exec(
		`INSERT INTO guild_hunts (guild_id, host_id, destination, level, hunt_data, cats_used) VALUES ($1, $2, $3, $4, $5, $6)`,
		guildID, hostID, destination, level, huntData, catsUsed)
	return err
}

// AcquireHunt marks a treasure hunt as acquired.
func (r *GuildRepository) AcquireHunt(huntID, charID uint32) error {
	return requireOneRow(r.db.Exec(`
		UPDATE guild_hunts h SET acquired=true
		WHERE h.id=$1 AND h.host_id=$2 AND NOT h.acquired
		  AND EXISTS (SELECT FROM guild_characters c WHERE c.guild_id=h.guild_id AND c.character_id=$2)`,
		huntID, charID))
}

type HuntReportAction uint16

const (
	registerHunt HuntReportAction = iota
	collectHunt
	claimHunt
)

// OperateHuntReport serializes collection and per-member claims on the same hunt.
func (r *GuildRepository) OperateHuntReport(huntID, charID uint32, action HuntReportAction, after time.Time) error {
	if action == registerHunt && huntID == 0 {
		return r.ClearTreasureHunt(charID)
	}
	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var collected, selected bool
	err = tx.QueryRow(`
		SELECT h.collected, COALESCE(c.treasure_hunt=h.id, false)
		FROM guild_hunts h JOIN guild_characters c ON h.guild_id=c.guild_id
		WHERE h.id=$1 AND c.character_id=$2 AND h.level=2 AND h.acquired AND h.start>$3
		FOR UPDATE OF h, c`, huntID, charID, after).Scan(&collected, &selected)
	if err != nil {
		return err
	}
	switch {
	case action == registerHunt && !collected:
		err = requireOneRow(tx.Exec(`UPDATE guild_characters SET treasure_hunt=$1 WHERE character_id=$2`, huntID, charID))
	case action == collectHunt && selected && !collected:
		if _, err = tx.Exec(`UPDATE guild_hunts SET collected=true WHERE id=$1`, huntID); err == nil {
			_, err = tx.Exec(`UPDATE guild_characters SET treasure_hunt=NULL WHERE treasure_hunt=$1`, huntID)
		}
	case action == claimHunt && collected:
		err = requireOneRow(tx.Exec(`
			INSERT INTO guild_hunts_claimed(hunt_id,character_id)
			SELECT $1,$2 WHERE NOT EXISTS (
				SELECT FROM guild_hunts_claimed WHERE hunt_id=$1 AND character_id=$2
			)`, huntID, charID))
	default:
		return errors.New("invalid treasure hunt transition")
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

const unclaimedGuildKills = `
	FROM kill_logs kl
	JOIN guild_characters hunter ON hunter.character_id=kl.character_id
	JOIN guild_characters claimant ON claimant.guild_id=hunter.guild_id
	WHERE claimant.guild_id=$1 AND claimant.character_id=$2 AND kl.quantity>0
	  AND kl.timestamp>=hunter.joined_at AND kl.timestamp>claimant.box_claimed AND kl.timestamp<=now()`

// ListGuildKills returns kill log entries for guild members since the character's last box claim.
func (r *GuildRepository) ListGuildKills(guildID, charID uint32) ([]*GuildKill, error) {
	rows, err := r.db.Queryx("SELECT kl.id, kl.monster"+unclaimedGuildKills, guildID, charID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var kills []*GuildKill
	for rows.Next() {
		kill := &GuildKill{}
		if err := rows.StructScan(kill); err != nil {
			continue
		}
		kills = append(kills, kill)
	}
	return kills, nil
}

// CountGuildKills returns the count of kill log entries for guild members since the character's last box claim.
func (r *GuildRepository) CountGuildKills(guildID, charID uint32) (int, error) {
	var count int
	err := r.db.QueryRow("SELECT COUNT(*)"+unclaimedGuildKills, guildID, charID).Scan(&count)
	return count, err
}

// ClearTreasureHunt clears the treasure_hunt field for a character on logout.
func (r *GuildRepository) ClearTreasureHunt(charID uint32) error {
	_, err := r.db.Exec(`UPDATE guild_characters SET treasure_hunt=NULL WHERE character_id=$1`, charID)
	return err
}

// InsertKillLog records a monster kill log entry for a character.
func (r *GuildRepository) InsertKillLog(charID uint32, monster int, quantity uint8, timestamp time.Time) error {
	_, err := r.db.Exec(`INSERT INTO kill_logs (character_id, monster, quantity, timestamp) VALUES ($1, $2, $3, $4)`, charID, monster, quantity, timestamp)
	return err
}
