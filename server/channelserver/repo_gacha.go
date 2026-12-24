package channelserver

import (
	"database/sql"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"
)

// GachaRepository centralizes all database access for gacha-related tables
// (gacha_shop, gacha_entries, gacha_items, gacha_stepup, gacha_box).
type GachaRepository struct {
	pool *sqlx.DB
	gachaQueries
}

type gachaQueries struct {
	db sqlx.Ext
}

// NewGachaRepository creates a new GachaRepository.
func NewGachaRepository(db *sqlx.DB, _ *zap.Logger) *GachaRepository {
	return &GachaRepository{pool: db, gachaQueries: gachaQueries{db: db}}
}

type gachaPrice struct {
	entryID    uint32
	itemType   uint8
	amount     uint32
	rolls      uint8
	dailyLimit uint8
	bonus      uint16
}

func (r gachaQueries) GetEntryForTransaction(gachaID uint32, rollID uint8) (gachaPrice, error) {
	var p gachaPrice
	err := r.db.QueryRowx(`SELECT id, item_type, item_number, rolls, COALESCE(daily_limit,0), COALESCE(frontier_points,0)
        FROM gacha_entries WHERE gacha_id=$1 AND entry_type=$2 AND entry_type < 10 FOR SHARE`, gachaID, rollID).
		Scan(&p.entryID, &p.itemType, &p.amount, &p.rolls, &p.dailyLimit, &p.bonus)
	return p, err
}

// Draw serializes account currency with per-character stock, limits and queued prizes.
func (r *GachaRepository) Draw(req gachaPlay, draw drawGacha) error {
	tx, err := r.pool.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var pending []byte
	var shopType uint8
	var trial uint32
	err = tx.QueryRow(`SELECT c.gacha_items, g.gacha_type, GREATEST(0,u.gacha_trial)
        FROM users u JOIN characters c ON c.user_id=u.id JOIN gacha_shop g ON g.id=$3
        WHERE u.id=$1 AND c.id=$2 AND NOT c.deleted
        AND COALESCE(c.hr,0)>=COALESCE(g.min_hr,0) AND `+rewardGRSQL+`>=COALESCE(g.min_gr,0)
        FOR UPDATE OF u,c FOR SHARE OF g`, req.userID, req.charID, req.gachaID).Scan(&pending, &shopType, &trial)
	if err != nil {
		return err
	}
	if shopType >= gachaBox {
		shopType = gachaBox
	}
	if shopType != req.kind {
		return errors.New("wrong gacha type")
	}

	q := gachaQueries{db: tx}
	price, err := q.GetEntryForTransaction(req.gachaID, req.rollType)
	if err != nil {
		return err
	}
	now := TimeAdjusted()
	if price.dailyLimit > 0 {
		err = requireOneRow(tx.Exec(`INSERT INTO gacha_daily_uses (character_id, entry_id, period_start, uses)
            VALUES ($1,$2,$3,1) ON CONFLICT (character_id,entry_id) DO UPDATE
            SET period_start=$3, uses=CASE WHEN gacha_daily_uses.period_start<$3 THEN 1 ELSE gacha_daily_uses.uses+1 END
            WHERE gacha_daily_uses.period_start<$3 OR gacha_daily_uses.uses<$4`,
			req.charID, price.entryID, gachaDayStart(now), price.dailyLimit))
		if err != nil {
			return err
		}
	}
	if err := price.pay(tx, req, trial); err != nil {
		return err
	}
	queue, err := draw(q, int(price.rolls), pending, now)
	if err != nil {
		return err
	}
	if err := requireOneRow(tx.Exec("UPDATE characters SET gacha_items=$1 WHERE id=$2", queue, req.charID)); err != nil {
		return err
	}
	return tx.Commit()
}

func (p gachaPrice) pay(tx *sqlx.Tx, req gachaPlay, trial uint32) error {
	var err error
	switch p.itemType {
	case 0:
		if p.amount != 0 {
			return errors.New("invalid free draw cost")
		}
	case 7, 10:
		// The client owns consumable items and zenny in its active save.
	case 17:
		err = requireOneRow(tx.Exec(`UPDATE characters SET netcafe_points=netcafe_points-$1 WHERE id=$2 AND netcafe_points>=$1`, p.amount, req.charID))
	case 19, 20:
		if trial >= p.amount {
			err = spendGachaCoins(tx, req.userID, p.amount, 0)
		} else {
			err = spendGachaCoins(tx, req.userID, 0, p.amount)
		}
	case 21:
		err = requireOneRow(tx.Exec(`UPDATE users SET frontier_points=frontier_points-$1 WHERE id=$2 AND frontier_points>=$1`, p.amount, req.userID))
	default:
		return errors.New("unsupported gacha cost type")
	}
	if err != nil {
		return err
	}
	if req.kind == gachaStepup && p.bonus > 0 {
		return requireOneRow(tx.Exec(`UPDATE users SET frontier_points=COALESCE(frontier_points,0)+$1 WHERE id=$2`, p.bonus, req.userID))
	}
	return nil
}

// GetRewardPool returns the entry_type=100 reward pool for a gacha, ordered by weight descending.
// Entries with no corresponding items in gacha_items are excluded.
func (r gachaQueries) GetRewardPool(gachaID uint32) ([]GachaEntry, error) {
	var entries []GachaEntry
	err := sqlx.Select(r.db, &entries, `SELECT e.id,e.weight,e.rarity FROM gacha_entries e
        WHERE e.gacha_id=$1 AND e.entry_type=100
        AND EXISTS (SELECT 1 FROM gacha_items gi WHERE gi.entry_id=e.id)
        ORDER BY e.weight DESC`, gachaID)
	return entries, err
}

func (r gachaQueries) GetItemsForEntry(entryID uint32) ([]GachaItem, error) {
	var items []GachaItem
	err := sqlx.Select(r.db, &items, `SELECT item_type,item_id,quantity FROM gacha_items WHERE entry_id=$1 ORDER BY id`, entryID)
	return items, err
}

func (r gachaQueries) GetGuaranteedItems(rollType uint8, gachaID uint32) ([]GachaItem, error) {
	var items []GachaItem
	err := sqlx.Select(r.db, &items, `SELECT item_type,item_id,quantity FROM gacha_items WHERE entry_id=(
        SELECT id FROM gacha_entries WHERE entry_type=$1 AND gacha_id=$2) ORDER BY id`, rollType, gachaID)
	return items, err
}

// Stepup methods

// GetStepupStep returns the current stepup step for a character on a gacha.
func (r gachaQueries) GetStepupStep(gachaID uint32, charID uint32) (uint8, error) {
	var step uint8
	err := r.db.QueryRowx(
		`SELECT step FROM gacha_stepup WHERE gacha_id = $1 AND character_id = $2`,
		gachaID, charID,
	).Scan(&step)
	return step, err
}

// GetStepupWithTime returns the current step and creation time for a stepup entry.
// Returns sql.ErrNoRows if no entry exists.
func (r gachaQueries) GetStepupWithTime(gachaID uint32, charID uint32) (uint8, time.Time, error) {
	var step uint8
	var createdAt time.Time
	err := r.db.QueryRowx(
		`SELECT step, COALESCE(created_at, '2000-01-01'::timestamptz) FROM gacha_stepup WHERE gacha_id = $1 AND character_id = $2`,
		gachaID, charID,
	).Scan(&step, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, err
	}
	return step, createdAt, err
}

// HasEntryType returns whether a gacha has any entries of the given type.
func (r gachaQueries) HasEntryType(gachaID uint32, entryType uint8) (bool, error) {
	var count int
	err := r.db.QueryRowx(
		`SELECT COUNT(1) FROM gacha_entries WHERE gacha_id = $1 AND entry_type = $2`,
		gachaID, entryType,
	).Scan(&count)
	return count > 0, err
}

// DeleteStepup removes the stepup state for a character on a gacha.
func (r gachaQueries) DeleteStepup(gachaID uint32, charID uint32) error {
	_, err := r.db.Exec(
		`DELETE FROM gacha_stepup WHERE gacha_id = $1 AND character_id = $2`,
		gachaID, charID,
	)
	return err
}

// InsertStepup records a new stepup step for a character on a gacha.
func (r gachaQueries) InsertStepup(gachaID uint32, step uint8, charID uint32) error {
	_, err := r.db.Exec(
		`INSERT INTO gacha_stepup (gacha_id, step, character_id) VALUES ($1, $2, $3)`,
		gachaID, step, charID,
	)
	return err
}

// Box gacha methods

// GetBoxEntryIDs returns the entry IDs already drawn for a box gacha.
func (r gachaQueries) GetBoxEntryIDs(gachaID uint32, charID uint32) ([]uint32, error) {
	var ids []uint32
	err := sqlx.Select(r.db, &ids, "SELECT entry_id FROM gacha_box WHERE gacha_id=$1 AND character_id=$2", gachaID, charID)
	return ids, err
}

// InsertBoxEntry records a drawn entry in a box gacha.
func (r gachaQueries) InsertBoxEntry(gachaID uint32, entryID uint32, charID uint32) error {
	_, err := r.db.Exec(
		`INSERT INTO gacha_box (gacha_id, entry_id, character_id) VALUES ($1, $2, $3)`,
		gachaID, entryID, charID,
	)
	return err
}

// DeleteBoxEntries resets all drawn entries for a box gacha.
func (r gachaQueries) DeleteBoxEntries(gachaID uint32, charID uint32) error {
	_, err := r.db.Exec(
		`DELETE FROM gacha_box WHERE gacha_id = $1 AND character_id = $2`,
		gachaID, charID,
	)
	return err
}

// Shop listing methods

// ListShop returns all gacha shop definitions.
func (r gachaQueries) ListShop() ([]Gacha, error) {
	var gachas []Gacha
	rows, err := r.db.Queryx(
		`SELECT id, min_gr, min_hr, name, url_banner, url_feature, url_thumbnail, wide, recommended, gacha_type, hidden FROM gacha_shop`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var g Gacha
		if err := rows.StructScan(&g); err == nil {
			gachas = append(gachas, g)
		}
	}
	return gachas, nil
}

// GetShopType returns the gacha_type for a gacha shop ID.
func (r gachaQueries) GetShopType(shopID uint32) (int, error) {
	var gachaType int
	err := r.db.QueryRowx(
		`SELECT gacha_type FROM gacha_shop WHERE id = $1`,
		shopID,
	).Scan(&gachaType)
	return gachaType, err
}

// GetAllEntries returns all entries for a gacha, ordered by weight descending.
func (r gachaQueries) GetAllEntries(gachaID uint32) ([]GachaEntry, error) {
	var entries []GachaEntry
	rows, err := r.db.Queryx(
		`SELECT entry_type, id, item_type, item_number, item_quantity, weight, rarity, rolls, daily_limit, frontier_points, COALESCE(name, '') AS name FROM gacha_entries WHERE gacha_id = $1 ORDER BY weight DESC`,
		gachaID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var entry GachaEntry
		if err := rows.StructScan(&entry); err == nil {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// GetWeightDivisor returns the total weight / 100000 for probability display.
func (r gachaQueries) GetWeightDivisor(gachaID uint32) (float64, error) {
	var divisor float64
	err := r.db.QueryRowx(
		`SELECT COALESCE(SUM(weight) / 100000.0, 0) AS chance FROM gacha_entries WHERE gacha_id = $1`,
		gachaID,
	).Scan(&divisor)
	return divisor, err
}
