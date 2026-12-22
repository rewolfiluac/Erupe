-- Register the Japanese PC rank rewards on both new and upgraded servers.
-- Keep the account at the time of the claim even if the character is later removed.
ALTER TABLE distribution
    ADD COLUMN IF NOT EXISTS account_wide BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS sort_order SMALLINT;
ALTER TABLE distributions_accepted ADD COLUMN IF NOT EXISTS user_id BIGINT;

UPDATE distributions_accepted a
SET user_id = c.user_id
FROM characters c
WHERE a.character_id = c.id AND a.user_id IS NULL;

-- Custom distributions may allow more than one claim.
CREATE INDEX IF NOT EXISTS distributions_accepted_character_idx
    ON distributions_accepted (distribution_id, character_id);
CREATE INDEX IF NOT EXISTS distributions_accepted_user_idx
    ON distributions_accepted (distribution_id, user_id);

-- Capcom notices 7883 (HR5/6), 11986 (HR2/4/5) and 12005 (GR1).
-- Each item row is [type, item ID, quantity] in display order.
DO $$
DECLARE
    reward RECORD;
    matched_ids INTEGER[];
    dist_id INTEGER;
    dist_seq REGCLASS := pg_get_serial_sequence('distribution', 'id');
    item_seq REGCLASS := pg_get_serial_sequence('distribution_items', 'id');
BEGIN
    -- Manually imported rewards can have IDs ahead of their sequences.
    PERFORM setval(dist_seq, max(id)) FROM distribution
    HAVING max(id) > COALESCE(pg_sequence_last_value(dist_seq), 0);
    PERFORM setval(item_seq, max(id)) FROM distribution_items
    HAVING max(id) > COALESCE(pg_sequence_last_value(item_seq), 0);

    FOR reward IN
        SELECT * FROM (VALUES
            (1, 'ＨＣへの招待状', 6, NULL, NULL, false, NULL,
             $desc$~C05HR6に到達したハンターへの褒賞です。

【達成条件】
・HR6以上（１キャラクター１回）

【プレゼントアイテム】
・ポルタチケット桜　300枚

売却するときはゼニーの所持上限にご注意ください。$desc$,
             ARRAY[
                 [7,  1472, 300] -- ポルタチケット桜
             ]),
            (2, 'HR5突破の褒賞品', 5, 999, NULL, false, NULL,
             $desc$~C05HR5を突破したハンターにギルドからの褒賞品です！

剛種武器は、武具工房の親方に話しかけて
「武器加工」＞「剛種武器生産」から作りたい武器種を
選択してください。

【達成条件】
・HR5以上

【プレゼントアイテム】
・コルーデFYシリーズ一式
・剛種武器「輝界白竜シリーズ」の生産素材
・剛力珠、ポルタチケット桜、ＧＰ交換券

詳細は、公式サイトでご確認ください。$desc$,
             ARRAY[
                 [1,  7382,   1], -- コルーデFYヘルム
                 [1,  7389,   1], -- コルーデFYキャップ
                 [2,  6691,   1], -- コルーデFYメイル
                 [2,  6698,   1], -- コルーデFYレジスト
                 [3,  6684,   1], -- コルーデFYアーム
                 [3,  6691,   1], -- コルーデFYガード
                 [4,  6838,   1], -- コルーデFYフォールド
                 [4,  6845,   1], -- コルーデFYコート
                 [0,  6684,   1], -- コルーデFYグリーヴ
                 [0,  6691,   1], -- コルーデFYレギンス
                 [7,   910,   8], -- 剛力珠
                 [7,  1472,  90], -- ポルタチケット桜
                 [7,  8174,  15], -- 喰血竜討伐の証
                 [7,  8175,  25], -- 輝界竜討伐の証
                 [7,  8143,  36], -- 輝界竜の甲殻
                 [7,  8146,   6], -- 輝界竜の尻尾
                 [7,  8142,  36], -- 輝界竜の鱗
                 [7,  1426,  20], -- 古龍種の厚鱗
                 [7,  1423,   4], -- 古龍種の剛角
                 [7,  1411,   5], -- 古龍種の剛爪
                 [7,  1420,   8], -- 古龍種の剛翼
                 [7,  2209,   6], -- 古龍種の珠
                 [7,  1410,   8], -- 古龍種の尖爪
                 [7,  1408,   6], -- 古龍種の特上皮
                 [7,  1405,   8], -- 古龍種の特上毛
                 [7,  1417,   4], -- 古龍種の特濃血
                 [7, 13190, 250] -- ＧＰ交換券
             ]),
            (3, '【ＨＲ２用】特典武具強化素材', 2, NULL, NULL, true, NULL,
             $desc$~C05特典武具の強化素材と狩りに役立つアイテムです。

【達成条件】
・HR2以上（１アカウント１回）

【プレゼントアイテム】
・鉄鉱石、大地の結晶、回復薬グレート、
　元気のみなもと、ポルタチケット桜など$desc$,
             ARRAY[
                 [7,  1472, 200], -- ポルタチケット桜
                 [7,     8, 200], -- 回復薬グレート
                 [7,  4358,  50], -- 回復薬Ｇ２
                 [7,    14,  50], -- 強走薬グレート
                 [7,    27, 100], -- 秘薬
                 [7,    28,  50], -- いにしえの秘薬
                 [7,  4952, 150], -- 元気のみなもと
                 [7,  1491,  50], -- 温冷ドリンク
                 [7,    73, 100], -- 音爆弾
                 [7,    72,  50], -- 閃光玉
                 [7,    84, 100], -- 落とし穴
                 [7,    85, 100], -- シビレ罠
                 [7,    80, 200], -- 捕獲用麻酔玉
                 [7,   216, 100], -- 鉄鉱石
                 [7,   217, 100], -- 大地の結晶
                 [7,   333, 100], -- ファンゴの毛皮
                 [7,   342, 100], -- ランポスの鱗
                 [7,   346, 100], -- ドスランポスの爪
                 [7,   335, 100], -- 大猪の皮
                 [7,   364, 100], -- 怪鳥の甲殻
                 [7,   374, 100], -- ゴム質の皮
                 [7,   428, 100], -- ブヨブヨした皮
                 [7,   392, 100], -- 雌火竜の鱗
                 [7,  1002, 100], -- 眠鳥の爪
                 [7,   408, 100] -- 火竜の鱗
             ]),
            (4, '【ＨＲ４用】特典武具強化素材', 4, NULL, NULL, true, NULL,
             $desc$~C05上位の特典武具を強化するための素材です。

【達成条件】
・HR4以上（１アカウント１回）

【プレゼントアイテム】
・肉球のコイン各種、棘竜の上鱗、
　ポルタチケット桜など$desc$,
             ARRAY[
                 [7,  1472, 200], -- ポルタチケット桜
                 [7,   374, 200], -- ゴム質の皮
                 [7,   428, 200], -- ブヨブヨした皮
                 [7,   392, 300], -- 雌火竜の鱗
                 [7,  1002, 200], -- 眠鳥の爪
                 [7,   408, 200], -- 火竜の鱗
                 [7,  1046, 300], -- 棘竜の上鱗
                 [7,  1795, 100], -- 呑竜の皮
                 [7,  1061, 200], -- 尾晶蠍の堅殻
                 [7,  1876, 200], -- 響狼の鋭爪
                 [7,  1729, 100], -- 肉球のコイン・銅
                 [7,  1730, 100], -- 肉球のコイン・銀
                 [7,  1731, 100], -- 肉球のコイン・金
                 [7,  2141, 100], -- 肉球のコイン・鉛
                 [7,  2140, 100] -- 肉球のコイン・鉄
             ]),
            (5, '【ＨＲ５用】特典武具強化素材', 5, NULL, NULL, true, NULL,
             $desc$~C05凄腕の特典武具を強化するための素材です。

【達成条件】
・HR5以上（１アカウント１回）

【プレゼントアイテム】
・秘伝の導き、秘伝の証【序】、
　ＨＣ肉球のメダル、ポルタチケット桜など$desc$,
             ARRAY[
                 [7,  1472, 200], -- ポルタチケット桜
                 [7,   392, 200], -- 雌火竜の鱗
                 [7,  1002, 400], -- 眠鳥の爪
                 [7,   408, 200], -- 火竜の鱗
                 [7,  1046, 100], -- 棘竜の上鱗
                 [7,  1795, 100], -- 呑竜の皮
                 [7,  1061, 200], -- 尾晶蠍の堅殻
                 [7,  1876, 200], -- 響狼の鋭爪
                 [7,  1271, 200], -- 牙獣種の牙
                 [7,  1376, 500], -- 鳥竜種の牙
                 [7,  3998, 200], -- 肉球のメダル
                 [7,  1729, 100], -- 肉球のコイン・銅
                 [7,  1730, 100], -- 肉球のコイン・銀
                 [7,  1731, 100], -- 肉球のコイン・金
                 [7,  5387, 300], -- 秘伝の導き
                 [7,  5384, 400], -- 秘伝の証【序】
                 [7,  5297, 100], -- 多殻蟹の岩殻
                 [7,  4958, 100], -- 跳緋獣の毛
                 [7,  5309, 100], -- 獰竜の鱗
                 [7,  5298, 100], -- 多殻蟹の岩爪
                 [7,  4964, 100], -- 跳緋獣の上毛
                 [7,  5316, 100], -- 獰竜の上鱗
                 [7,  3985, 100], -- 極龍の爪
                 [7,  5383, 400], -- ＨＣ肉球のメダル
                 [7,  1269, 100], -- 牙獣種の上毛皮
                 [7,  1290, 300], -- 甲殻種の堅殻
                 [7,  1325, 100], -- 飛竜種の鱗
                 [7,  3537, 200], -- 蛮竜の鱗
                 [7,  1377, 200], -- 鳥竜種の鋭牙
                 [7,  2645, 100], -- 氷狐竜の鱗
                 [7,  1394, 100], -- 鳥竜種の尾
                 [7,  1326, 100], -- 飛竜種の上鱗
                 [7,  1877, 100], -- 響狼の剛毛
                 [7,  1328, 100], -- 飛竜種の血
                 [7,  1444, 100], -- モンスターの上油
                 [7,  1380, 100], -- 鳥竜種の尖爪
                 -- Notice 11986 lists two separate 100-item entries for 1269.
                 [7,  1269, 100], -- 牙獣種の上毛皮
                 [7,   986, 100], -- 轟竜の上鱗
                 [7,  1343, 100], -- 飛竜種の顎
                 [7,  1016, 100], -- 溶岩竜の上鱗
                 [7,  1307, 100] -- 飛竜種の骨
             ]),
            (6, 'Ｇ級武器・防具を強化しよう！', NULL, NULL, 1, true, 4,
             $desc$~C05Ｇ級武器・防具の強化に必要な素材です。

【達成条件】
・GR1以上（１アカウント１回）
・ハンターライフコースが有効であること

【プレゼントアイテム】
・碧武玉、蒼武玉、紅武玉、黄武玉
・輝累石、絢累石、極征貢献証$desc$,
             ARRAY[
                 [7,  7268,  39], -- 碧武玉
                 [7,  7269,  26], -- 蒼武玉
                 [7,  7270,  26], -- 紅武玉
                 [7,  7271,  13], -- 黄武玉
                 [7,  7479, 120], -- 輝累石
                 [7,  7480, 120], -- 絢累石
                 [7,  7267, 330] -- 極征貢献証
             ])
        ) AS catalog(sort_order, event_name, min_hr, max_hr, min_gr, account_wide, rights, description, items)
    LOOP
        SELECT array_agg(id ORDER BY id) INTO matched_ids
        FROM distribution
        WHERE type = 1 AND character_id IS NULL
          AND (event_name = reward.event_name
               OR (reward.event_name = 'HR5突破の褒賞品' AND event_name = 'HR5 Welcome Pack'));

        IF matched_ids IS NULL THEN
            INSERT INTO distribution (type, event_name) VALUES (1, reward.event_name)
            RETURNING id INTO dist_id;
        ELSE
            -- Previous installs could create an extra HR5 distribution in the seed step.
            dist_id := matched_ids[1];
            IF cardinality(matched_ids) > 1 THEN
                UPDATE distributions_accepted SET distribution_id = dist_id
                WHERE distribution_id = ANY(matched_ids) AND distribution_id <> dist_id;

                DELETE FROM distribution_items
                WHERE distribution_id = ANY(matched_ids) AND distribution_id <> dist_id;
                DELETE FROM distribution WHERE id = ANY(matched_ids) AND id <> dist_id;
            END IF;

            -- The history has no primary key. Collapse only repeat claims of this one-time gift.
            DELETE FROM distributions_accepted a USING distributions_accepted b
            WHERE a.distribution_id = dist_id AND b.distribution_id = dist_id
              AND a.character_id = b.character_id AND a.user_id IS NOT DISTINCT FROM b.user_id
              AND a.ctid > b.ctid;
        END IF;

        UPDATE distribution
        SET event_name = reward.event_name, description = reward.description,
            times_acceptable = 1, deadline = NULL, selection = false,
            min_hr = reward.min_hr, max_hr = reward.max_hr, min_gr = reward.min_gr,
            max_gr = NULL, min_sr = NULL, max_sr = NULL, rights = reward.rights,
            account_wide = reward.account_wide, sort_order = reward.sort_order
        WHERE id = dist_id;

        -- Retain the existing item IDs when the ordered contents already match.
        IF (SELECT array_agg(ARRAY[item_type, item_id, quantity] ORDER BY id)
            FROM distribution_items WHERE distribution_id = dist_id) IS DISTINCT FROM reward.items THEN
            DELETE FROM distribution_items WHERE distribution_id = dist_id;
            INSERT INTO distribution_items (distribution_id, item_type, item_id, quantity)
            SELECT dist_id, reward.items[n][1], reward.items[n][2], reward.items[n][3]
            FROM generate_subscripts(reward.items, 1) AS n
            ORDER BY n;
        END IF;
    END LOOP;
END $$;
