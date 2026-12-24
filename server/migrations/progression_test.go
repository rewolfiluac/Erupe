package migrations

import (
	"fmt"
	"testing"

	"go.uber.org/zap"
)

func TestProgressionRewardsFreshInstall(t *testing.T) {
	db := testDB(t)
	defer func() { _ = db.Close() }()
	log := zap.NewNop()
	if _, err := Migrate(db, log); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplySeedData(db, log); err != nil {
		t.Fatal(err)
	}
	if n, err := Migrate(db, log); err != nil || n != 0 {
		t.Fatalf("restart applied %d migrations, err %v", n, err)
	}

	type reward struct {
		Name            string
		HR, GR, Rights  int
		Shared          bool
		Lines, Quantity int
	}
	want := []reward{
		{"ＨＣへの招待状", 998, 0, 0, false, 1, 300},
		{"HR5突破の褒賞品", 299, 0, 0, false, 27, 545},
		{"【ＨＲ２用】特典武具強化素材", 30, 0, 0, true, 25, 2600},
		{"【ＨＲ４用】特典武具強化素材", 99, 0, 0, true, 15, 2600},
		{"【ＨＲ５用】特典武具強化素材", 299, 0, 0, true, 41, 6700},
		{"Ｇ級武器・防具を強化しよう！", 0, 1, 4, true, 7, 674},
	}
	var got []reward
	err := db.Select(&got, `
		SELECT d.event_name AS name, COALESCE(d.min_hr, 0) AS hr,
		       COALESCE(d.min_gr, 0) AS gr, COALESCE(d.rights, 0) AS rights,
		       d.account_wide AS shared, count(i.id) AS lines, sum(i.quantity) AS quantity
		FROM distribution d LEFT JOIN distribution_items i ON i.distribution_id = d.id
		WHERE d.type = 1 AND d.character_id IS NULL AND d.times_acceptable = 1 AND d.deadline IS NULL
		GROUP BY d.id ORDER BY d.sort_order, d.id DESC`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("fresh install has %d progression rewards, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("reward %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestProgressionSavedHRUpgrade(t *testing.T) {
	db := testDB(t)
	defer func() { _ = db.Close() }()
	all, err := readMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureVersionTable(db); err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.version <= 30 {
			if err := applyMigration(db, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	db.MustExec(`
		INSERT INTO users (id, username, password) VALUES (10, 'owner', 'test');
		INSERT INTO characters (id, user_id) VALUES (11, 10);
		INSERT INTO distributions_accepted (distribution_id, character_id, user_id)
		    SELECT id, 11, 10 FROM distribution WHERE min_hr=2;
		INSERT INTO distribution (type,event_name,character_id,min_hr)
		    VALUES (1,'HR5突破の褒賞品',11,5), (1,'Custom',NULL,5);
		UPDATE distribution SET min_hr=500 WHERE min_hr=6;`)
	if _, err := Migrate(db, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.Get(&ok, `
		SELECT EXISTS (SELECT FROM distributions_accepted a JOIN distribution d
		               ON d.id=a.distribution_id WHERE d.min_hr=30 AND a.user_id=10 AND a.character_id=11)
		   AND (SELECT count(*) FROM distribution WHERE min_hr=299)=2
		   AND (SELECT count(*) FROM distribution WHERE min_hr=5)=2
		   AND EXISTS (SELECT FROM distribution WHERE min_hr=500)`); err != nil || !ok {
		t.Fatalf("v30 upgrade lost history or changed a custom rank, err %v", err)
	}
}

func TestProgressionRewardsUpgrade(t *testing.T) {
	all, err := readMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{23, 24, 29} {
		t.Run(fmt.Sprintf("from_v%d", version), func(t *testing.T) {
			db := testDB(t)
			defer func() { _ = db.Close() }()
			if err := ensureVersionTable(db); err != nil {
				t.Fatal(err)
			}
			for _, m := range all {
				if m.version <= version {
					if err := applyMigration(db, m); err != nil {
						t.Fatal(err)
					}
				}
			}
			db.MustExec(`
				INSERT INTO users (id, username, password) VALUES (10, 'owner', 'test');
				INSERT INTO characters (id, user_id) VALUES (11, 10), (12, 10), (13, 10);
				INSERT INTO distributions_accepted (distribution_id, character_id)
					SELECT d.id, c.id FROM distribution d CROSS JOIN characters c
					WHERE d.event_name='HR5突破の褒賞品' AND c.id IN (11, 13);
				INSERT INTO distribution (id, type, event_name, character_id)
					VALUES (2, 1, 'HR5突破の褒賞品', NULL), (3, 1, 'HR5突破の褒賞品', 11);
				INSERT INTO distribution_items (distribution_id, item_type, item_id, quantity)
					VALUES (2, 7, 910, 8), (3, 7, 910, 3);
				INSERT INTO distributions_accepted (distribution_id, character_id)
					VALUES (2, 12), (2, 13), (3, 11);`)
			if _, err := Migrate(db, zap.NewNop()); err != nil {
				t.Fatal(err)
			}
			var claims []int
			if err := db.Select(&claims, `
				SELECT a.character_id FROM distributions_accepted a
				JOIN distribution d ON d.id = a.distribution_id
				WHERE d.event_name='HR5突破の褒賞品' AND d.character_id IS NULL
				  AND a.user_id=10 AND d.id<>2 ORDER BY a.character_id`); err != nil {
				t.Fatal(err)
			}
			if len(claims) != 3 || claims[0] != 11 || claims[1] != 12 || claims[2] != 13 {
				t.Fatalf("merged claims = %v, want one per character", claims)
			}
			var ok bool
			if err := db.Get(&ok, `
				SELECT NOT EXISTS (SELECT FROM distribution WHERE id=2)
				   AND NOT EXISTS (SELECT FROM distributions_accepted WHERE distribution_id=2)
				   AND NOT EXISTS (SELECT FROM distribution_items WHERE distribution_id=2)
				   AND EXISTS (SELECT FROM distributions_accepted a
				               JOIN distribution_items i USING (distribution_id)
				               WHERE distribution_id=3 AND a.character_id=11 AND i.quantity=3)`); err != nil || !ok {
				t.Fatalf("duplicate survived or personal reward changed: %v", err)
			}
		})
	}
}
