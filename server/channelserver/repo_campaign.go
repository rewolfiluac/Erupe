package channelserver

import (
	"context"
	"database/sql"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

const activeCampaignsSQL = `
    SELECT campaign.id, campaign.reward_type, campaign.end_time, GREATEST(1,campaign.stamps) AS required
    FROM campaigns campaign JOIN characters c ON c.id=$1 AND NOT c.deleted
    WHERE campaign.start_time <= statement_timestamp() AND statement_timestamp() < campaign.end_time
      AND COALESCE(c.hr,0) >= COALESCE(campaign.min_hr,-1)
      AND (COALESCE(campaign.max_hr,-1) < 0 OR COALESCE(c.hr,0) <= campaign.max_hr)
      AND ` + rewardGRSQL + ` >= COALESCE(campaign.min_gr,-1)
      AND (COALESCE(campaign.max_gr,-1) < 0 OR ` + rewardGRSQL + ` <= campaign.max_gr)
      AND COALESCE(campaign.min_sr,-1) <= 0 AND COALESCE(campaign.max_sr,-1) < 0`

const unlockedCampaignsSQL = `
    SELECT c.*, EXISTS (SELECT 1 FROM campaign_quest q WHERE q.campaign_id=c.id AND q.character_id=$1) AS completed
    FROM (` + activeCampaignsSQL + `) c
    WHERE c.required <= (SELECT COUNT(*) FROM campaign_state s WHERE s.campaign_id=c.id AND s.character_id=$1)`

const availableCampaignRewardsSQL = `
    SELECT r.campaign_id, r.id, r.item_type, r.quantity, r.item_id,
           CASE WHEN r.item_type=9 THEN c.end_time ELSE to_timestamp(0) END AS deadline
    FROM campaign_rewards r JOIN (` + unlockedCampaignsSQL + `) c ON c.id=r.campaign_id
    WHERE (c.reward_type<>2 OR (r.item_type<>9) = c.completed)
      AND NOT EXISTS (SELECT 1 FROM campaign_rewards_claimed h WHERE h.character_id=$1 AND h.reward_id=r.id)`

func campaignState(db *sqlx.DB, charID, campaignID uint32) ([]uint32, bool, error) {
	var stamps []uint32
	if err := db.Select(&stamps, "SELECT id FROM campaign_state WHERE character_id=$1 AND campaign_id=$2 ORDER BY id", charID, campaignID); err != nil {
		return nil, false, err
	}
	var ready bool
	err := db.Get(&ready, `SELECT EXISTS(SELECT 1 FROM (`+unlockedCampaignsSQL+`) u WHERE u.id=$2)`, charID, campaignID)
	return stamps, ready, err
}

func applyCampaignCode(db *sqlx.DB, charID, campaignID uint32, code string) error {
	tx, err := db.BeginTxx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var multi bool
	if err = tx.Get(&multi, "SELECT multi FROM campaign_codes WHERE code=$1 AND campaign_id=$2 FOR UPDATE", code, campaignID); err != nil {
		return err
	}
	if err = requireOneRow(tx.Exec(`INSERT INTO campaign_state(character_id,campaign_id,code)
        SELECT $1,c.id,$3 FROM (`+activeCampaignsSQL+`) c
        WHERE c.id=$2 AND NOT EXISTS (
          SELECT 1 FROM campaign_state WHERE code=$3 AND (NOT $4 OR character_id=$1)
        )`, charID, campaignID, code, multi)); err != nil {
		return err
	}
	return tx.Commit()
}

func listCampaignRewards(db *sqlx.DB, charID, campaignID uint32) ([]CampaignReward, error) {
	var items []CampaignReward
	err := db.Select(&items, `SELECT id,item_type,quantity,item_id,deadline
        FROM (`+availableCampaignRewardsSQL+`) r WHERE campaign_id=$2 ORDER BY id`, charID, campaignID)
	return items, err
}

func claimCampaignRewards(db *sqlx.DB, charID uint32, ids []uint32) error {
	if len(ids) == 0 {
		return sql.ErrNoRows
	}
	result, err := db.Exec(`WITH eligible AS (
        SELECT id FROM (`+availableCampaignRewardsSQL+`) r WHERE id=ANY($2::integer[])
    ) INSERT INTO campaign_rewards_claimed(character_id,reward_id)
      SELECT $1,id FROM eligible WHERE (SELECT COUNT(*) FROM eligible)=cardinality($2::integer[]) ORDER BY id`,
		charID, pq.Array(ids))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != int64(len(ids)) {
		return sql.ErrNoRows
	}
	return err
}

const campaignQuestSQL = `
    SELECT MIN(c.id) FROM (` + unlockedCampaignsSQL + `) c
    JOIN campaign_rewards r ON r.campaign_id=c.id AND r.item_type=9
    JOIN event_quests q ON q.quest_id=r.item_id AND q.quest_type=$3
    WHERE c.reward_type=2 AND NOT c.completed AND q.id=$2
      AND (NOT $5 OR EXISTS (
        SELECT 1 FROM campaign_rewards_claimed h WHERE h.character_id=$1 AND h.reward_id=r.id
      ))
      AND COALESCE($4,q.start_time) <= statement_timestamp()
      AND (COALESCE(q.active_days,0)<=0 OR statement_timestamp() < COALESCE($4,q.start_time) + q.active_days * interval '24 hours')
    HAVING COUNT(DISTINCT c.id)=1`

func campaignQuestAvailable(db *sqlx.DB, charID uint32, quest EventQuest) bool {
	if db == nil {
		return false
	}
	var id uint32
	start := sql.NullTime{Time: quest.StartTime, Valid: !quest.StartTime.IsZero()}
	return db.Get(&id, campaignQuestSQL, charID, quest.ID, QuestTypeSpecialTool, start, false) == nil
}

func completeCampaignQuest(db *sqlx.DB, charID, questID uint32) error {
	return requireOneRow(db.Exec(`INSERT INTO campaign_quest(character_id,campaign_id)
      SELECT $1,id FROM (`+campaignQuestSQL+`) AS eligible(id)`, charID, questID, QuestTypeSpecialTool, nil, true))
}
