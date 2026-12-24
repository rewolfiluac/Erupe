package channelserver

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"erupe-ce/common/mhfitem"

	"github.com/jmoiron/sqlx"
)

// StampRepository centralizes all database access for the stamps table.
type StampRepository struct {
	db *sqlx.DB
}

// NewStampRepository creates a new StampRepository.
func NewStampRepository(db *sqlx.DB) *StampRepository {
	return &StampRepository{db: db}
}

// GetChecked returns the last check time for the given stamp type ("hl" or "ex").
func (r *StampRepository) GetChecked(charID uint32, stampType string) (time.Time, error) {
	var lastCheck time.Time
	err := r.db.QueryRow(fmt.Sprintf("SELECT %s_checked FROM stamps WHERE character_id=$1", stampType), charID).Scan(&lastCheck)
	return lastCheck, err
}

// Init inserts a new stamps record for a character with both check times set to now.
func (r *StampRepository) Init(charID uint32, now time.Time) error {
	_, err := r.db.Exec("INSERT INTO stamps (character_id, hl_checked, ex_checked) VALUES ($1, $2, $2)", charID, now)
	return err
}

// SetChecked updates the check time for a given stamp type.
func (r *StampRepository) SetChecked(charID uint32, stampType string, now time.Time) error {
	_, err := r.db.Exec(fmt.Sprintf(`UPDATE stamps SET %s_checked=$1 WHERE character_id=$2`, stampType), now, charID)
	return err
}

// IncrementTotal increments the total stamp count for a given stamp type.
func (r *StampRepository) IncrementTotal(charID uint32, stampType string) error {
	_, err := r.db.Exec(fmt.Sprintf("UPDATE stamps SET %s_total=%s_total+1 WHERE character_id=$1", stampType, stampType), charID)
	return err
}

// GetTotals returns the total and redeemed counts for a given stamp type.
func (r *StampRepository) GetTotals(charID uint32, stampType string) (total, redeemed uint16, err error) {
	err = r.db.QueryRow(fmt.Sprintf("SELECT %s_total, %s_redeemed FROM stamps WHERE character_id=$1", stampType, stampType), charID).Scan(&total, &redeemed)
	return
}

// CheckWeekly inserts only the requested stamp. The other course may still be earned this week.
func (r *StampRepository) CheckWeekly(charID uint32, kind string) (total, redeemed uint16, updated bool, err error) {
	if kind != "hl" && kind != "ex" {
		return 0, 0, false, errors.New("invalid stamp type")
	}
	q := fmt.Sprintf(`INSERT INTO stamps (character_id,%[1]s_total,%[1]s_checked) VALUES ($1,1,$2)
 ON CONFLICT (character_id) DO UPDATE SET %[1]s_total=stamps.%[1]s_total+1,%[1]s_checked=$2
 WHERE stamps.%[1]s_checked IS NULL OR stamps.%[1]s_checked < $3
 RETURNING %[1]s_total,%[1]s_redeemed`, kind)
	err = r.db.QueryRow(q, charID, TimeAdjusted(), TimeWeekStart()).Scan(&total, &redeemed)
	if errors.Is(err, sql.ErrNoRows) {
		total, redeemed, err = r.GetTotals(charID, kind)
		return total, redeemed, false, err
	}
	return total, redeemed, err == nil, err
}

func (r *StampRepository) ExchangeYearly(charID uint32) (uint16, uint16, error) {
	return r.exchange(charID, "hl", true)
}

func (r *StampRepository) Exchange(charID uint32, stampType string) (uint16, uint16, error) {
	return r.exchange(charID, stampType, false)
}

func (r *StampRepository) exchange(charID uint32, kind string, yearly bool) (total, redeemed uint16, err error) {
	if kind != "hl" && kind != "ex" {
		return 0, 0, errors.New("invalid stamp type")
	}
	q := fmt.Sprintf(`UPDATE stamps SET %[1]s_redeemed=%[1]s_redeemed+8
 WHERE character_id=$1 AND %[1]s_redeemed>=0 AND %[1]s_total-%[1]s_redeemed>=8
 RETURNING %[1]s_total,%[1]s_redeemed`, kind)
	if yearly {
		q = `UPDATE stamps SET hl_total=hl_total-48, hl_redeemed=hl_redeemed-48
      WHERE character_id=$1 AND hl_redeemed>=48 AND hl_total>=hl_redeemed
      RETURNING hl_total,hl_redeemed`
	}
	tx, err := r.db.Beginx()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = tx.QueryRow(q, charID).Scan(&total, &redeemed); err != nil {
		return 0, 0, err
	}
	if err = saveStampGift(tx, charID, stampTicket(kind, yearly)); err != nil {
		return 0, 0, err
	}
	return total, redeemed, tx.Commit()
}

func saveStampGift(tx *sqlx.Tx, charID uint32, gift mhfitem.MHFItemStack) error {
	return updateWarehouseBox(tx, charID, giftBoxIndex, func(box *warehouseBox) error {
		return box.addItems([]mhfitem.MHFItemStack{gift})
	})
}

// GetMonthlyClaimed returns the last monthly item claim time for the given type.
func (r *StampRepository) GetMonthlyClaimed(charID uint32, monthlyType string) (time.Time, error) {
	var claimed time.Time
	err := r.db.QueryRow(
		fmt.Sprintf("SELECT COALESCE(%s_claimed, to_timestamp(0)) FROM stamps WHERE character_id=$1", monthlyType), charID,
	).Scan(&claimed)
	return claimed, err
}

func (r *StampRepository) SetMonthlyClaimed(charID uint32, monthlyType string, now time.Time) error {
	if monthlyType != "monthly" && monthlyType != "monthly_hl" && monthlyType != "monthly_ex" {
		return errors.New("invalid monthly type")
	}
	q := fmt.Sprintf(`INSERT INTO stamps (character_id,%[1]s_claimed) VALUES ($1,$2)
 ON CONFLICT (character_id) DO UPDATE SET %[1]s_claimed=$2
 WHERE stamps.%[1]s_claimed IS NULL OR stamps.%[1]s_claimed<$3`, monthlyType)
	return requireOneRow(r.db.Exec(q, charID, now, time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())))
}

func (r *StampRepository) StampCard(charID uint32, delta uint16) (stampcardResult, error) {
	var result stampcardResult
	if delta >= 15 {
		return result, errors.New("stamp increment covers an entire reward tier")
	}
	tx, err := r.db.Beginx()
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	var total int
	err = tx.QueryRow(`UPDATE characters c SET stampcard=stampcard+$2 WHERE id=$1 AND stampcard>=0
 RETURNING COALESCE(hr,0),`+rewardGRSQL+`,stampcard`, charID, delta).Scan(&result.hr, &result.gr, &total)
	if err != nil {
		return result, err
	}
	result.stamps = uint16(total)
	previous := total - int(delta)
	if total/30 > previous/30 {
		result.tier = 2
	} else if total/15 > previous/15 {
		result.tier = 1
	}
	if result.tier != 0 {
		result.gift = stampcardGift(result.hr, result.tier)
		if err := saveStampGift(tx, charID, result.gift); err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}
