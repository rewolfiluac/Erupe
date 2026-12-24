-- ZZ guide thresholds use the HR values stored in the save.
UPDATE distribution AS d
SET min_hr = gate.saved_hr
FROM (VALUES
    ('【ＨＲ２用】特典武具強化素材', 2, 30),
    ('【ＨＲ４用】特典武具強化素材', 4, 99),
    ('【ＨＲ５用】特典武具強化素材', 5, 299),
    ('HR5突破の褒賞品',              5, 299),
    ('ＨＣへの招待状',              6, 998)
) AS gate(name, display_hr, saved_hr)
WHERE d.type = 1 AND d.character_id IS NULL
  AND d.event_name = gate.name AND d.min_hr = gate.display_hr;
