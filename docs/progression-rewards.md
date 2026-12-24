# Rank rewards in MHF-ZZ

Open the guide's 「各種アイテムの受取」 → 「イベント報酬の受取」 menu to claim a reward. Reaching a rank unlocks the entry. Lower-rank rewards remain available until claimed. The two HR5 entries have separate histories, as shown in the [Japanese PC menu](https://monhanonline.com/mhf/Kouryaku/image/gotoG/HR5ItemGet.jpg).

| Minimum rank | Menu entry | One claim per | Reward |
|---|---|---|---|
| HR2 | 【ＨＲ２用】特典武具強化素材 | Account | 25 item stacks |
| HR4 | 【ＨＲ４用】特典武具強化素材 | Account | 15 item stacks |
| HR5 | 【ＨＲ５用】特典武具強化素材 | Account | 41 stacks of 40 items |
| HR5 | HR5突破の褒賞品 | Character | Both コルーデFY sets and 17 item stacks |
| HR6 | ＨＣへの招待状 | Character | 300 ポルタチケット桜 |
| GR1 with Hunter Life | Ｇ級武器・防具を強化しよう！ | Account | 7 item stacks |

The [equipment materials notice](https://web.archive.org/web/20191218001121/http://cog-members.mhf-z.jp/sp/news/11986.html) lists 牙獣種の上毛皮 twice at 100 each. The HR5 materials pack keeps both entries pending confirmation of the live quantity. The [HR5 and HR6 notice](https://web.archive.org/web/20191218013052/http://cog-members.mhf-z.jp/sp/news/7883.html) specifies the final ticket reward despite the older HC name. The five new descriptions summarize the notices in Japanese.

The [G-rank notice](https://web.archive.org/web/20191218044459/http://cog-members.mhf-z.jp/sp/news/12005.html) requires active Hunter Life. The server checks the account rights and `DefaultCourses`. To reproduce the [final free-access period](https://web.archive.org/web/20191218001352/http://cog-members.mhf-z.jp/sp/news/14289.html), include course ID `2` in `DefaultCourses`. This grants Hunter Life server-wide. An account with Hunter Life already has bit `4` set.

## Upgrades and retries

[Migration 0030](../server/migrations/sql/0030_progression_distributions.sql) installs all six entries on startup. It matches global type-1 entries by the names above, including the old `HR5 Welcome Pack` alias. It keeps the oldest matching ID, merges claim history and restores the catalog contents. Give custom global rewards distinct names before upgrading. Character-specific rewards keep their own IDs. There is no separate distribution seed to import.

[Migration 0032](../server/migrations/sql/0032_progression_saved_hr.sql) corrects the five stock HR thresholds on new and existing databases. The server compares the saved HR with `distribution.min_hr` and `max_hr`. For the Japanese ZZ client, use the following values when configuring rewards.

| Displayed HR | 1 | 2 | 3 | 4 | 5 | 6 | 7 |
|---|---|---|---|---|---|---|---|
| Saved HR | 1 | 30 | 50 | 99 | 299 | 998 | 999 |

The update matches the original global reward names and thresholds. It preserves IDs, claim history and customized thresholds. Rewards already claimed early remain claimed. For G-rank checks, the server ignores a cached GR when the saved HR is below 999.

Erupe delivers equipment and items to the character's warehouse gift box (index 10). A failed claim leaves the gift box and claim history unchanged. After making space or repairing invalid warehouse data, retry through the same menu. The original client's storage limit and exact inventory destination have not been verified.

Earlier builds could lose equipment before the warehouse existed or delete claim records during an upgrade. Missing history and equipment already moved out of the gift box cannot be distinguished reliably after the fact. Check backups before compensating individual characters. The migration does not reissue previously claimed rewards.
