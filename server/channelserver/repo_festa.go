package channelserver

import (
	"context"
	"database/sql"
	"errors"

	"erupe-ce/common/mhfcourse"

	"github.com/jmoiron/sqlx"
)

// FestaRepository centralizes all database access for festa-related tables
// (events, festa_registrations, festa_submissions, festa_prizes, festa_prizes_accepted, festa_trials, guild_characters).
type FestaRepository struct {
	db *sqlx.DB
}

// NewFestaRepository creates a new FestaRepository.
func NewFestaRepository(db *sqlx.DB) *FestaRepository {
	return &FestaRepository{db: db}
}

// FestaEvent represents a festa event row.
type FestaEvent struct {
	ID        uint32 `db:"id"`
	StartTime uint32 `db:"start_time"`
}

// FestaGuildRanking holds a guild's ranking result for a trial or daily window.
type FestaGuildRanking struct {
	GuildID   uint32
	GuildName string
	Team      FestivalColor
	Souls     uint32
}

// CleanupAll removes all festa state: events, registrations, submissions, accepted prizes, and trial votes.
func (r *FestaRepository) CleanupAll() error {
	for _, q := range []string{
		"DELETE FROM events WHERE event_type='festa'",
		"DELETE FROM festa_registrations",
		"DELETE FROM festa_submissions",
		"DELETE FROM festa_prizes_accepted",
		"UPDATE guild_characters SET trial_vote=NULL",
	} {
		if _, err := r.db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// InsertEvent creates a new festa event with the given start time.
func (r *FestaRepository) InsertEvent(startTime uint32) error {
	_, err := r.db.Exec(
		"INSERT INTO events (event_type, start_time) VALUES ('festa', to_timestamp($1)::timestamp without time zone)",
		startTime,
	)
	return err
}

// GetFestaEvents returns all festa events (id and start_time as epoch).
func (r *FestaRepository) GetFestaEvents() ([]FestaEvent, error) {
	var events []FestaEvent
	rows, err := r.db.Queryx("SELECT id, (EXTRACT(epoch FROM start_time)::int) as start_time FROM events WHERE event_type='festa' ORDER BY start_time,id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e FestaEvent
		if err := rows.StructScan(&e); err != nil {
			continue
		}
		events = append(events, e)
	}
	return events, nil
}

// GetTeamSouls returns the total souls for a given team color ("blue" or "red").
func (r *FestaRepository) GetTeamSouls(team string) (uint32, error) {
	var souls uint32
	err := r.db.QueryRow(
		`SELECT COALESCE(SUM(fs.souls), 0) AS souls FROM festa_registrations fr LEFT JOIN festa_submissions fs ON fr.guild_id = fs.guild_id AND fr.team = $1`,
		team,
	).Scan(&souls)
	return souls, err
}

// GetTrialsWithMonopoly returns all festa trials with their computed monopoly color.
func (r *FestaRepository) GetTrialsWithMonopoly() ([]FestaTrial, error) {
	var trials []FestaTrial
	rows, err := r.db.Queryx(`SELECT ft.*,
		COALESCE(CASE
			WHEN COUNT(gc.id) FILTER (WHERE fr.team = 'blue' AND gc.trial_vote = ft.id) >
				 COUNT(gc.id) FILTER (WHERE fr.team = 'red' AND gc.trial_vote = ft.id)
			THEN CAST('blue' AS public.festival_color)
			WHEN COUNT(gc.id) FILTER (WHERE fr.team = 'red' AND gc.trial_vote = ft.id) >
				 COUNT(gc.id) FILTER (WHERE fr.team = 'blue' AND gc.trial_vote = ft.id)
			THEN CAST('red' AS public.festival_color)
		END, CAST('none' AS public.festival_color)) AS monopoly
		FROM public.festa_trials ft
		LEFT JOIN public.guild_characters gc ON ft.id = gc.trial_vote
		LEFT JOIN public.festa_registrations fr ON gc.guild_id = fr.guild_id
		GROUP BY ft.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var trial FestaTrial
		if err := rows.StructScan(&trial); err != nil {
			continue
		}
		trials = append(trials, trial)
	}
	return trials, nil
}

// GetTopGuildForTrial returns the top-scoring guild for a given trial type.
// Returns sql.ErrNoRows if no submissions exist.
func (r *FestaRepository) GetTopGuildForTrial(trialType uint16) (FestaGuildRanking, error) {
	var ranking FestaGuildRanking
	var temp uint32
	ranking.Team = FestivalColorNone
	err := r.db.QueryRow(`
		SELECT fs.guild_id, g.name, fr.team, SUM(fs.souls) as _
		FROM festa_submissions fs
		LEFT JOIN festa_registrations fr ON fs.guild_id = fr.guild_id
		LEFT JOIN guilds g ON fs.guild_id = g.id
		WHERE fs.trial_type = $1
		GROUP BY fs.guild_id, g.name, fr.team
		ORDER BY _ DESC LIMIT 1
	`, trialType).Scan(&ranking.GuildID, &ranking.GuildName, &ranking.Team, &temp)
	return ranking, err
}

// GetTopGuildInWindow returns the top-scoring guild within a time window (epoch seconds).
// Returns sql.ErrNoRows if no submissions exist.
func (r *FestaRepository) GetTopGuildInWindow(start, end uint32) (FestaGuildRanking, error) {
	var ranking FestaGuildRanking
	var temp uint32
	ranking.Team = FestivalColorNone
	err := r.db.QueryRow(`
		SELECT fs.guild_id, g.name, fr.team, SUM(fs.souls) as _
		FROM festa_submissions fs
		LEFT JOIN festa_registrations fr ON fs.guild_id = fr.guild_id
		LEFT JOIN guilds g ON fs.guild_id = g.id
		WHERE EXTRACT(EPOCH FROM fs.timestamp)::int > $1 AND EXTRACT(EPOCH FROM fs.timestamp)::int < $2
		GROUP BY fs.guild_id, g.name, fr.team
		ORDER BY _ DESC LIMIT 1
	`, start, end).Scan(&ranking.GuildID, &ranking.GuildName, &ranking.Team, &temp)
	return ranking, err
}

// GetCharSouls returns the total souls submitted by a character.
func (r *FestaRepository) GetCharSouls(charID uint32) (uint32, error) {
	var souls uint32
	err := r.db.QueryRow(
		`SELECT COALESCE((SELECT SUM(souls) FROM festa_submissions WHERE character_id=$1), 0)`,
		charID,
	).Scan(&souls)
	return souls, err
}

// HasClaimedMainPrize checks if a character has claimed the main festa prize (prize_id=0).
func (r *FestaRepository) HasClaimedMainPrize(charID uint32) bool {
	var exists uint32
	err := r.db.QueryRow("SELECT prize_id FROM festa_prizes_accepted WHERE prize_id=0 AND character_id=$1", charID).Scan(&exists)
	return err == nil
}

// VoteTrial sets a character's trial vote.
func (r *FestaRepository) VoteTrial(charID uint32, trialID uint32) error {
	_, err := r.db.Exec(`UPDATE guild_characters SET trial_vote=$1 WHERE character_id=$2`, trialID, charID)
	return err
}

// RegisterGuild registers a guild for a festa team.
func (r *FestaRepository) RegisterGuild(guildID uint32, team string) error {
	tx, err := r.db.BeginTxx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id uint32
	if err = tx.Get(&id, "SELECT id FROM guilds WHERE id=$1 FOR UPDATE", guildID); err != nil {
		return err
	}
	if err = requireOneRow(tx.Exec(`INSERT INTO festa_registrations(guild_id,team)
        SELECT $1,$2 WHERE NOT EXISTS (SELECT 1 FROM festa_registrations WHERE guild_id=$1)`, id, team)); err != nil {
		return err
	}
	return tx.Commit()
}

// SubmitSouls records soul submissions for a character within a transaction.
// All entries are inserted; callers should pre-filter zero values.
func (r *FestaRepository) SubmitSouls(charID, guildID uint32, souls []uint16) error {
	tx, err := r.db.BeginTxx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for i, s := range souls {
		if _, err := tx.Exec(`INSERT INTO festa_submissions VALUES ($1, $2, $3, $4, now())`, charID, guildID, i, s); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Progress and the final claim share the same round, course and soul rules.
func (r *FestaRepository) Progress(player festaPlayer) (festaProgress, error) {
	return readFestaProgress(r.db, player)
}

func readFestaProgress(db sqlx.Queryer, player festaPlayer) (festaProgress, error) {
	var f festaProgress
	if player.override == 0 {
		return f, sql.ErrNoRows
	}
	var start uint32
	err := db.QueryRowx(`SELECT id,EXTRACT(epoch FROM start_time)::bigint FROM events
        WHERE event_type='festa' ORDER BY start_time DESC,id DESC LIMIT 1 FOR SHARE`).Scan(&f.eventID, &start)
	if player.override >= 1 && player.override <= 3 {
		if errors.Is(err, sql.ErrNoRows) {
			f.eventID = festaIDSentinel
			err = nil
		}
		start = debugFestaStart(uint32(player.override))
	}
	if err != nil {
		return f, err
	}
	times := festaTimestamps(start)
	now := uint32(TimeAdjusted().Unix())
	f.enrolling = times[0] <= now && now < times[1]
	f.hunting = times[1] <= now && now < times[2]
	f.rewarding = times[3] <= now && now < times[4]

	var rights uint32
	var hr, gr uint16
	var member GuildMember
	err = db.QueryRowx(`SELECT gc.guild_id, u.rights, COALESCE(c.hr,0), `+rewardGRSQL+`, g.leader_id=c.id,gc.order_index,
        EXISTS(SELECT 1 FROM festa_registrations r WHERE r.guild_id=gc.guild_id AND r.team IN ('blue','red')),
        EXISTS(SELECT 1 FROM festa_prizes_accepted a WHERE a.character_id=c.id AND a.prize_id=0)
        FROM characters c JOIN users u ON u.id=c.user_id
        JOIN guild_characters gc ON gc.character_id=c.id JOIN guilds g ON g.id=gc.guild_id
        WHERE c.id=$1 AND NOT c.deleted AND NOT EXISTS (
            SELECT 1 FROM guild_applications ga WHERE ga.guild_id=g.id AND ga.character_id=c.id AND ga.application_type='applied'
        ) FOR SHARE OF gc,u,c`, player.charID).Scan(&f.guildID, &rights, &hr, &gr, &member.IsLeader, &member.OrderIndex, &f.registered, &f.claimed)
	if err != nil {
		return f, err
	}
	f.officer = member.IsLeader || member.IsSubLeader()
	f.tier = festaTier(player.mode, hr, gr)
	courses, _ := mhfcourse.GetCourseStruct(rights, player.defaultCourses)
	f.course = mhfcourse.CourseExists(2, courses) || mhfcourse.CourseExists(27, courses) ||
		mhfcourse.CourseExists(26, courses) || mhfcourse.CourseExists(9, courses) || mhfcourse.CourseExists(30, courses)
	err = db.QueryRowx(`SELECT COALESCE(SUM(souls) FILTER (WHERE character_id=$1),0),COALESCE(SUM(souls),0)
        FROM festa_submissions WHERE guild_id=$2 AND timestamp>=to_timestamp($3) AND timestamp<to_timestamp($4)`,
		player.charID, f.guildID, times[1], times[2]).Scan(&f.personal, &f.total)
	return f, err
}

const festaPrizeAcceptedSQL = `EXISTS (
    SELECT 1 FROM festa_prizes_accepted a JOIN festa_prizes prev ON prev.id=a.prize_id
    WHERE a.character_id=$1 AND (prev.id=p.id OR
        (prev.type=p.type AND prev.souls_req=p.souls_req AND prev.tier<>p.tier))
)`

// A separate statement after the lock sees any previous claimant's commit.
// The main prize uses ID zero. Milestones are also available during the hunt.
func (r *FestaRepository) ClaimPrize(player festaPlayer, claim festaClaim) error {
	tx, err := r.db.BeginTxx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.Exec(`SELECT c.id FROM users u JOIN characters c ON c.user_id=u.id
        WHERE c.id=$1 FOR UPDATE OF u,c`, player.charID); err != nil {
		return err
	}
	f, err := readFestaProgress(tx, player)
	if err != nil {
		return err
	}
	if claim.kind == "main" {
		if !f.canClaimMain() || claim.prizeID != 0 || claim.eventID != f.eventID || claim.guildID != f.guildID {
			return sql.ErrNoRows
		}
	} else {
		if !f.course || !f.registered || (!f.hunting && !f.rewarding) || f.personal == 0 || claim.prizeID == 0 {
			return sql.ErrNoRows
		}
		souls := f.personal
		if claim.kind == "guild" {
			souls = f.total
		}
		var id uint32
		err = tx.Get(&id, `SELECT p.id FROM festa_prizes p
            WHERE p.id=$2 AND p.type=$3 AND p.souls_req<=$5
            AND (p.tier=$4 OR EXISTS (
                SELECT 1 FROM festa_prizes_accepted a JOIN festa_prizes prev ON prev.id=a.prize_id
                WHERE a.character_id=$1 AND prev.type=p.type AND prev.souls_req=p.souls_req AND prev.tier=p.tier
            ))
            AND NOT `+festaPrizeAcceptedSQL+` FOR SHARE`,
			player.charID, claim.prizeID, claim.kind, f.tier, souls)
		if err != nil {
			return err
		}
	}
	if err = requireOneRow(tx.Exec("INSERT INTO festa_prizes_accepted(prize_id,character_id) VALUES ($1,$2)", claim.prizeID, player.charID)); err != nil {
		return err
	}
	return tx.Commit()
}

// ListPrizes returns festa prizes of the given type with a claimed flag for the character.
func (r *FestaRepository) ListPrizes(charID uint32, prizeType string) ([]Prize, error) {
	var prizes []Prize
	err := r.db.Select(&prizes, `SELECT id,tier,souls_req,item_id,num_item,
        (`+festaPrizeAcceptedSQL+`)::int AS claimed
        FROM festa_prizes p WHERE type=$2 ORDER BY id`, charID, prizeType)
	return prizes, err
}
