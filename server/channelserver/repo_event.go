package channelserver

import (
	"context"
	"database/sql"
	"time"

	"github.com/jmoiron/sqlx"
)

// EventQuest represents a row from the event_quests table.
type EventQuest struct {
	ID           uint32    `db:"id"`
	MaxPlayers   uint8     `db:"max_players"`
	QuestType    uint8     `db:"quest_type"`
	QuestID      int       `db:"quest_id"`
	Mark         uint32    `db:"mark"`
	Flags        int       `db:"flags"`
	StartTime    time.Time `db:"start_time"`
	ActiveDays   int       `db:"active_days"`
	InactiveDays int       `db:"inactive_days"`
}

// EventRepository centralizes all database access for event-related tables.
type EventRepository struct {
	db *sqlx.DB
}

// NewEventRepository creates a new EventRepository.
func NewEventRepository(db *sqlx.DB) *EventRepository {
	return &EventRepository{db: db}
}

// GetFeatureWeapon returns the featured weapon bitfield for a given start time.
func (r *EventRepository) GetFeatureWeapon(startTime time.Time) (activeFeature, error) {
	var af activeFeature
	err := r.db.QueryRowx(`SELECT start_time, featured FROM feature_weapon WHERE start_time=$1`, startTime).StructScan(&af)
	return af, err
}

// InsertFeatureWeapon stores a new featured weapon entry.
func (r *EventRepository) InsertFeatureWeapon(startTime time.Time, features uint32) error {
	_, err := r.db.Exec(`INSERT INTO feature_weapon VALUES ($1, $2)`, startTime, features)
	return err
}

func lockedBoosts(tx *sqlx.Tx, charID uint32) (time.Time, []loginBoost, error) {
	var daily sql.NullTime
	if err := tx.QueryRow("SELECT boost_time FROM characters WHERE id=$1 FOR UPDATE", charID).Scan(&daily); err != nil {
		return time.Time{}, nil, err
	}
	if _, err := tx.Exec(`UPDATE login_boost SET expiration=$2,reset=$3
    WHERE char_id=$1 AND reset>$3 AND reset<=$4 AND expiration<=$4`, charID, TimeWeekStart(), time.Time{}, TimeAdjusted()); err != nil {
		return time.Time{}, nil, err
	}
	var boosts []loginBoost
	if err := tx.Select(&boosts, "SELECT week_req,expiration,reset FROM login_boost WHERE char_id=$1 ORDER BY week_req", charID); err != nil {
		return time.Time{}, nil, err
	}
	return daily.Time, boosts, nil
}

func (r *EventRepository) GetLoginBoosts(charID uint32) ([]loginBoost, time.Time, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	daily, boosts, err := lockedBoosts(tx, charID)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(boosts) == 0 {
		err = tx.Select(&boosts, `INSERT INTO login_boost (char_id,week_req,expiration,reset)
   SELECT $1,week,$2,$3 FROM generate_series(1,5) AS week ORDER BY week
   RETURNING week_req,expiration,reset`, charID, TimeWeekStart(), time.Time{})
		if err != nil {
			return nil, time.Time{}, err
		}
	}
	return boosts, daily, tx.Commit()
}

func (r *EventRepository) HasActiveLoginBoost(charID uint32, now time.Time) (bool, error) {
	var active bool
	err := r.db.Get(&active, `SELECT EXISTS (SELECT 1 FROM login_boost WHERE char_id=$1 AND reset>$2 AND expiration>$3)`, charID, time.Time{}, now)
	return active, err
}

// ActivateBoost serializes both types on the character row. Week zero is the daily cafe boost.
func (r *EventRepository) ActivateBoost(charID uint32, week uint8, duration time.Duration) (time.Time, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	daily, boosts, err := lockedBoosts(tx, charID)
	if err != nil {
		return time.Time{}, err
	}
	now := TimeAdjusted()
	if daily.After(now) || duration <= 0 {
		return time.Time{}, nil
	}
	ready := false
	for _, b := range boosts {
		current := b.status(now)
		if !current.Reset.IsZero() && current.Expiration.After(now) {
			return time.Time{}, nil
		}
		if current.WeekReq == week && current.Active && current.Reset.IsZero() {
			ready = true
		}
	}
	until := now.Add(duration)
	if week == 0 {
		if !daily.Add(-duration).Before(TimeMidnight()) {
			return time.Time{}, nil
		}
		err = requireOneRow(tx.Exec("UPDATE characters SET boost_time=$1 WHERE id=$2", until, charID))
	} else if ready {
		err = requireOneRow(tx.Exec(`UPDATE login_boost SET expiration=$1, reset=$2 WHERE char_id=$3 AND week_req=$4`, until, TimeWeekNext(), charID, week))
	} else {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return until, tx.Commit()
}

// GetEventQuests returns all event quest rows ordered by quest_id.
func (r *EventRepository) GetEventQuests() ([]EventQuest, error) {
	var result []EventQuest
	err := r.db.Select(&result, "SELECT id, COALESCE(max_players, 4) AS max_players, quest_type, quest_id, COALESCE(mark, 0) AS mark, COALESCE(flags, -1) AS flags, start_time, COALESCE(active_days, 0) AS active_days, COALESCE(inactive_days, 0) AS inactive_days FROM event_quests ORDER BY quest_id")
	return result, err
}

// EventQuestUpdate pairs a quest ID with its new start time.
type EventQuestUpdate struct {
	ID        uint32
	StartTime time.Time
}

// UpdateEventQuestStartTimes batch-updates start times within a single transaction.
func (r *EventRepository) UpdateEventQuestStartTimes(updates []EventQuestUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	tx, err := r.db.BeginTxx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range updates {
		if _, err := tx.Exec("UPDATE event_quests SET start_time = $1 WHERE id = $2", u.StartTime, u.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
