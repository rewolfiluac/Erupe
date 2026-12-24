package channelserver

import (
	"database/sql"

	"github.com/jmoiron/sqlx"
)

// ShopRepository centralizes all database access for shop-related tables.
type ShopRepository struct {
	db *sqlx.DB
}

// NewShopRepository creates a new ShopRepository.
func NewShopRepository(db *sqlx.DB) *ShopRepository {
	return &ShopRepository{db: db}
}

// GetShopItems returns shop items with per-character purchase counts.
func (r *ShopRepository) GetShopItems(shopType uint8, shopID uint32, charID uint32) ([]ShopItem, error) {
	var result []ShopItem
	err := r.db.Select(&result, `SELECT id, item_id, cost, quantity, min_hr, min_sr, min_gr, store_level, max_quantity,
            LEAST(65535,COALESCE((SELECT bought FROM shop_items_bought WHERE shop_item_id=si.id AND character_id=$3), 0)) as used_quantity,
            road_floors, road_fatalis FROM shop_items si WHERE shop_type=$1 AND shop_id=$2
            `, shopType, shopID, charID)
	return result, err
}

type shopPurchase struct {
	ID, Quantity uint32
}

// Validate the whole cart against the same character and roll back all counts
// if a later line exceeds a limit, including another line for the same item.
func (r *ShopRepository) RecordPurchases(charID uint32, purchases []shopPurchase) error {
	if len(purchases) == 0 {
		return sql.ErrNoRows
	}
	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var hr, gr, stages uint32
	err = tx.QueryRow(`SELECT COALESCE(c.hr,0), `+rewardGRSQL+`,
         GREATEST(COALESCE(rs.max_stages_mp,0), COALESCE(rs.max_stages_sp,0))
         FROM characters c LEFT JOIN rengoku_score rs ON rs.character_id=c.id
         WHERE c.id=$1 AND NOT c.deleted FOR UPDATE OF c`, charID).Scan(&hr, &gr, &stages)
	if err != nil {
		return err
	}
	for _, item := range purchases {
		var limit uint32
		err = tx.QueryRow(`SELECT COALESCE(max_quantity,0) FROM shop_items
            WHERE id=$1 AND COALESCE(min_hr,0)<=$2 AND COALESCE(min_gr,0)<=$3
            AND COALESCE(min_sr,0)=0 AND COALESCE(road_floors,0)<=$4
            AND COALESCE(road_fatalis,0)=0 FOR SHARE`,
			item.ID, hr, gr, stages).Scan(&limit)
		if err != nil {
			return err
		}
		if item.Quantity == 0 || (limit != 0 && item.Quantity > limit) {
			return sql.ErrNoRows
		}
		err = requireOneRow(tx.Exec(`INSERT INTO shop_items_bought (character_id, shop_item_id, bought)
           VALUES ($1,$2,$3) ON CONFLICT (character_id, shop_item_id)
           DO UPDATE SET bought = shop_items_bought.bought + EXCLUDED.bought
           WHERE $4::integer=0 OR shop_items_bought.bought + EXCLUDED.bought <= $4`,
			charID, item.ID, item.Quantity, limit))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetFpointItem returns the quantity and fpoints cost for a frontier point item.
func (r *ShopRepository) GetFpointItem(tradeID uint32, itemType, itemID uint16, buy bool) (quantity, fpoints int, err error) {
	err = r.db.QueryRow(`SELECT quantity, fpoints FROM fpoint_items WHERE id=$1 AND item_type=$2 AND item_id=$3
        AND buyable=$4 AND quantity BETWEEN 1 AND 65535 AND fpoints BETWEEN 1 AND 65535`, tradeID, itemType, itemID, buy).Scan(&quantity, &fpoints)
	return
}

// GetFpointExchangeList returns all frontier point exchange items ordered by buyable status.
func (r *ShopRepository) GetFpointExchangeList() ([]FPointExchange, error) {
	var result []FPointExchange
	err := r.db.Select(&result, `SELECT id, item_type, item_id, quantity, fpoints, buyable FROM fpoint_items ORDER BY buyable DESC`)
	return result, err
}
