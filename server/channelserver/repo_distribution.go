package channelserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
)

var errDistributionNotClaimable = errors.New("distribution is not claimable")

// DistributionRepository centralizes all database access for the distribution,
// distribution_items, and distributions_accepted tables.
type DistributionRepository struct {
	db *sqlx.DB
}

// NewDistributionRepository creates a new DistributionRepository.
func NewDistributionRepository(db *sqlx.DB) *DistributionRepository {
	return &DistributionRepository{db: db}
}

const distributionsSQL = `
	SELECT d.id, event_name, description, COALESCE(d.rights, 0) AS rights,
		COALESCE(selection, false) AS selection, times_acceptable,
		COALESCE(min_hr, -1) AS min_hr, COALESCE(max_hr, -1) AS max_hr,
		COALESCE(min_sr, -1) AS min_sr, COALESCE(max_sr, -1) AS max_sr,
		COALESCE(min_gr, -1) AS min_gr, COALESCE(max_gr, -1) AS max_gr,
		(SELECT count(*) FROM distributions_accepted a
		 WHERE a.distribution_id = d.id AND
			((d.account_wide AND a.user_id = c.user_id)
			 OR (NOT d.account_wide AND a.character_id = c.id))) AS times_accepted,
		COALESCE(deadline, TO_TIMESTAMP(0)) AS deadline
	FROM distribution d JOIN characters c ON c.id = $1
	WHERE (d.character_id = c.id OR d.character_id IS NULL) AND d.type = $2`

const distributionItemsSQL = `
	SELECT id, item_type, COALESCE(item_id, 0) AS item_id, COALESCE(quantity, 0) AS quantity
	FROM distribution_items WHERE distribution_id = $1 ORDER BY id`

func (r *DistributionRepository) List(charID uint32, distType uint8) ([]Distribution, error) {
	var dists []Distribution
	err := r.db.Select(&dists, distributionsSQL+" ORDER BY d.sort_order NULLS LAST, d.id DESC", charID, distType)
	return dists, err
}

func (r *DistributionRepository) GetItems(distributionID uint32) ([]DistributionItem, error) {
	var items []DistributionItem
	err := r.db.Select(&items, distributionItemsSQL, distributionID)
	return items, err
}

// Claim locks the account before counting acceptances. Under READ COMMITTED
// the next statement sees the previous claimant's commit, even on another channel.
func (r *DistributionRepository) Claim(req DistributionClaim, prepare func(distributionOffer) (distributionGrant, error)) error {
	tx, err := r.db.BeginTxx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var offer distributionOffer
	err = tx.QueryRow(`
		SELECT COALESCE(c.hr, 0), COALESCE(c.gr, 0), u.rights
		FROM users u JOIN characters c ON c.user_id = u.id
		WHERE u.id = $1 AND c.id = $2 AND NOT c.deleted
		FOR UPDATE OF u, c`, req.UserID, req.CharID).Scan(&offer.hr, &offer.gr, &offer.rights)
	if errors.Is(err, sql.ErrNoRows) {
		return errDistributionNotClaimable
	}
	if err != nil {
		return fmt.Errorf("lock distribution recipient: %w", err)
	}
	err = tx.Get(&offer.distribution, distributionsSQL+" AND d.id = $3 FOR SHARE OF d",
		req.CharID, req.DistributionType, req.DistributionID)
	if errors.Is(err, sql.ErrNoRows) {
		return errDistributionNotClaimable
	}
	if err != nil {
		return fmt.Errorf("load distribution: %w", err)
	}
	if err := tx.Select(&offer.items, distributionItemsSQL, req.DistributionID); err != nil {
		return fmt.Errorf("load distribution items: %w", err)
	}
	grant, err := prepare(offer)
	if err != nil {
		return err
	}
	if len(grant.items) > 0 || len(grant.equipment) > 0 {
		if err := updateWarehouseBox(tx, req.CharID, giftBoxIndex, grant.addGifts); err != nil {
			return fmt.Errorf("save distribution gifts: %w", err)
		}
	}
	if err := grant.creditPoints(tx, req); err != nil {
		return fmt.Errorf("credit distribution points: %w", err)
	}
	err = requireOneRow(tx.Exec(`
		INSERT INTO distributions_accepted (distribution_id, character_id, user_id)
		VALUES ($1, $2, $3)`, req.DistributionID, req.CharID, req.UserID))
	if err != nil {
		return fmt.Errorf("record distribution acceptance: %w", err)
	}
	return tx.Commit()
}

func (g distributionGrant) creditPoints(tx *sqlx.Tx, req DistributionClaim) error {
	if g.netcafe != 0 {
		if err := requireOneRow(tx.Exec(`UPDATE characters
			SET netcafe_points = LEAST(COALESCE(netcafe_points, 0)::bigint + $1, $2)
			WHERE id = $3`, g.netcafe, g.config.GameplayOptions.MaximumNP, req.CharID)); err != nil {
			return err
		}
	}
	if g.premium != 0 || g.trial != 0 || g.frontier != 0 {
		if err := requireOneRow(tx.Exec(`UPDATE users SET
			gacha_premium = COALESCE(gacha_premium, 0) + $1,
			gacha_trial = COALESCE(gacha_trial, 0) + $2,
			frontier_points = COALESCE(frontier_points, 0) + $3
			WHERE id = $4`, g.premium, g.trial, g.frontier, req.UserID)); err != nil {
			return err
		}
	}
	if g.rp == 0 {
		return nil
	}
	var data, hash []byte
	if err := tx.QueryRow("SELECT savedata, savedata_hash FROM characters WHERE id=$1", req.CharID).Scan(&data, &hash); err != nil {
		return err
	}
	lastBackup, err := lastCharacterBackup(tx, req.CharID)
	if err != nil {
		return err
	}
	if slot, due := nextBackupSlot(lastBackup); due {
		if err := saveCharacterBackup(tx, req.CharID, slot, data); err != nil {
			return err
		}
	}
	data, hash, err = g.addRP(data, hash)
	if err != nil {
		return err
	}
	return requireOneRow(tx.Exec("UPDATE characters SET savedata=$1, savedata_hash=$2 WHERE id=$3", data, hash, req.CharID))
}

// GetDescription returns the description text for a distribution.
func (r *DistributionRepository) GetDescription(distributionID uint32) (string, error) {
	var desc string
	err := r.db.QueryRow("SELECT description FROM distribution WHERE id = $1", distributionID).Scan(&desc)
	return desc, err
}
