package channelserver

import "time"

// ListMeals returns all meals for a guild.
func (r *GuildRepository) ListMeals(guildID uint32) ([]*GuildMeal, error) {
	rows, err := r.db.Queryx("SELECT id, meal_id, level, created_at FROM guild_meals WHERE guild_id = $1", guildID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var meals []*GuildMeal
	for rows.Next() {
		meal := &GuildMeal{}
		if err := rows.StructScan(meal); err != nil {
			continue
		}
		meals = append(meals, meal)
	}
	return meals, nil
}

// CreateMeal inserts a new guild meal and returns the new ID.
func (r *GuildRepository) CreateMeal(guildID, mealID, level uint32, createdAt time.Time) (uint32, error) {
	var id uint32
	err := r.db.QueryRow(
		"INSERT INTO guild_meals (guild_id, meal_id, level, created_at) VALUES ($1, $2, $3, $4) RETURNING id",
		guildID, mealID, level, createdAt).Scan(&id)
	return id, err
}

// UpdateMeal updates an existing guild meal's fields.
func (r *GuildRepository) UpdateMeal(mealID, newMealID, level uint32, createdAt time.Time) error {
	_, err := r.db.Exec("UPDATE guild_meals SET meal_id = $1, level = $2, created_at = $3 WHERE id = $4",
		newMealID, level, createdAt, mealID)
	return err
}

// ClaimHuntBox consumes only kills made since this member's previous claim.
func (r *GuildRepository) ClaimHuntBox(charID uint32, claimedAt time.Time) error {
	return requireOneRow(r.db.Exec(`
		UPDATE guild_characters claimant SET box_claimed=$1
		WHERE claimant.character_id=$2 AND EXISTS (
			SELECT FROM kill_logs k JOIN guild_characters hunter ON hunter.character_id=k.character_id
			WHERE hunter.guild_id=claimant.guild_id AND k.quantity>0
			  AND k.timestamp>=hunter.joined_at AND k.timestamp>claimant.box_claimed AND k.timestamp<=$1
		)`, claimedAt, charID))
}
