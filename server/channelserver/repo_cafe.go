package channelserver

import (
	"database/sql"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// CafeRepository centralizes all database access for cafe-related tables.
type CafeRepository struct {
	db *sqlx.DB
}

// NewCafeRepository creates a new CafeRepository.
func NewCafeRepository(db *sqlx.DB) *CafeRepository {
	return &CafeRepository{db: db}
}

func lockCafeWeek(tx *sqlx.Tx, charID uint32) (int64, time.Time, error) {
	var seconds int64
	var reset sql.NullTime
	if err := tx.QueryRow(`SELECT COALESCE(cafe_time,0),cafe_reset FROM characters WHERE id=$1 FOR UPDATE`, charID).Scan(&seconds, &reset); err != nil {
		return 0, time.Time{}, err
	}
	if reset.Valid && reset.Time.After(TimeAdjusted()) {
		return seconds, reset.Time, nil
	}
	if reset.Valid {
		seconds = 0
		if _, err := tx.Exec("DELETE FROM cafe_accepted WHERE character_id=$1", charID); err != nil {
			return 0, time.Time{}, err
		}
	}
	next := TimeWeekNext()
	_, err := tx.Exec("UPDATE characters SET cafe_time=$2,cafe_reset=$3 WHERE id=$1", charID, seconds, next)
	return seconds, next, err
}

// Duration stores elapsed time when a cafe visit ends.
func (r *CafeRepository) Duration(charID uint32, addSeconds int64) (int64, time.Time, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return 0, time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	seconds, reset, err := lockCafeWeek(tx, charID)
	if err != nil {
		return 0, time.Time{}, err
	}
	if addSeconds > 0 {
		seconds += addSeconds
		if err := requireOneRow(tx.Exec("UPDATE characters SET cafe_time=$2 WHERE id=$1", charID, seconds)); err != nil {
			return 0, time.Time{}, err
		}
	}
	return seconds, reset, tx.Commit()
}

// ResetAccepted deletes all accepted cafe bonuses for a character.
func (r *CafeRepository) ResetAccepted(charID uint32) error {
	_, err := r.db.Exec(`DELETE FROM cafe_accepted WHERE character_id=$1`, charID)
	return err
}

// GetBonuses returns all cafe bonuses with their claimed status for a character.
func (r *CafeRepository) GetBonuses(charID uint32) ([]CafeBonus, error) {
	if _, _, err := r.Duration(charID, 0); err != nil {
		return nil, err
	}
	var result []CafeBonus
	err := r.db.Select(&result, `
	SELECT cb.id, time_req, item_type, item_id, quantity,
	(
		SELECT count(*)
		FROM cafe_accepted ca
		WHERE cb.id = ca.cafe_id AND ca.character_id = $1
	)::int::bool AS claimed
	FROM cafebonus cb ORDER BY id ASC;`, charID)
	return result, err
}

const eligibleCafeBonuses = `SELECT id,time_req,item_type,item_id,quantity
 FROM cafebonus cb WHERE time_req <= $2
 AND NOT EXISTS (SELECT 1 FROM cafe_accepted WHERE cafe_id=cb.id AND character_id=$1)`

func (r *CafeRepository) GetClaimable(charID uint32, elapsedSec int64) ([]CafeBonus, error) {
	seconds, _, err := r.Duration(charID, 0)
	if err != nil {
		return nil, err
	}
	var result []CafeBonus
	err = r.db.Select(&result, eligibleCafeBonuses+" ORDER BY id", charID, seconds+elapsedSec)
	return result, err
}

func (r *CafeRepository) ClaimBonuses(charID uint32, ids []uint32, elapsedSec int64, limit int) error {
	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	seconds, _, err := lockCafeWeek(tx, charID)
	if err != nil {
		return err
	}
	var bonuses []CafeBonus
	if err = tx.Select(&bonuses, eligibleCafeBonuses+" AND id=ANY($3::integer[]) FOR SHARE", charID, seconds+elapsedSec, pq.Array(ids)); err != nil {
		return err
	}
	if len(bonuses) == 0 || len(bonuses) != len(ids) {
		return errors.New("unavailable cafe bonus")
	}
	var points int64
	for _, b := range bonuses {
		if b.ItemType == 17 {
			points += int64(b.Quantity)
		}
		if err := requireOneRow(tx.Exec("INSERT INTO cafe_accepted (cafe_id,character_id) VALUES ($1,$2)", b.ID, charID)); err != nil {
			return err
		}
	}
	if points > 0 {
		if err := requireOneRow(tx.Exec(`UPDATE characters SET netcafe_points=LEAST(COALESCE(netcafe_points,0)::bigint+$2,$3) WHERE id=$1`, charID, points, limit)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetBonusItem returns the item type and quantity for a specific cafe bonus.
func (r *CafeRepository) GetBonusItem(bonusID uint32) (itemType, quantity uint32, err error) {
	err = r.db.QueryRow(`SELECT cb.id, item_type, quantity FROM cafebonus cb WHERE cb.id=$1`, bonusID).Scan(&bonusID, &itemType, &quantity)
	return
}

// AcceptBonus records that a character has accepted a cafe bonus.
func (r *CafeRepository) AcceptBonus(bonusID, charID uint32) error {
	_, err := r.db.Exec("INSERT INTO cafe_accepted VALUES ($1, $2)", bonusID, charID)
	return err
}
