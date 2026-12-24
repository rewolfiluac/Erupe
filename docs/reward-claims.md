# Reward claims on Japanese ZZ

On startup, [migration 0031](../server/migrations/sql/0031_gacha_daily_uses.sql) creates the daily gacha counters and [migration 0032](../server/migrations/sql/0032_progression_saved_hr.sql) updates the [guide's HR thresholds](./progression-rewards.md). The counters start empty. Existing balances, gifts and claim records stay in place. Review backups before correcting old claims or negative balances.

## Checks at the time of receipt

| Reward | Server checks |
|---|---|
| Guide | Saved HR and GR, course, recipient, deadline and account or character limit. A character below internal HR999 cannot use a cached GR. The existing HR999 and GRP0 conversion still yields GR1. |
| Campaign | Active dates, rank bounds, code redemption, required stamps and prior claims. Quest completion requires the character to have collected the matching quest entry. A batch with an unavailable or repeated reward ID fails in full. |
| Hunter Festival | Event phase, registered guild, course, personal contribution, soul threshold and prize tier. The main prize also requires the correct event and guild. Once a character starts a milestone, its remaining items stay on that tier. |
| Guild and mail | Guild membership, adventure return, treasure discovery, recent kills and available RP. Only the recipient can collect a valid attachment, once. |
| Weekly and monthly benefits | HL and EX stamps accrue separately each week. A ticket costs eight available stamps. The annual gift uses 48 redeemed HL stamps. A failed warehouse write rolls back the exchange. Monthly claims are separate for the standard, HL and EX categories. |
| Daily and cafe benefits | Daily NP is 1, plus 3 for HL and 1 for EX. Cafe duration counts time on the cafe course in the current week. An N subscription alone does not qualify for duration bonuses or daily cafe boosts. Login and daily boosts cannot overlap. |
| Gacha | Saved ranks, entry type, available server currency, step order, remaining box prizes and pending prize capacity. A configured daily limit counts purchases per character and price tier, resetting at noon JST. A failed draw leaves the counter and balance unchanged. |
| Exchanges | Catalog IDs, ranks, quantity caps, the higher solo or multiplayer Road floor record, FP trade direction and item identity. Server balances cannot be overdrawn. |

## Limits of server verification

* The server has no saved SR or Road Fatalis count. It rejects rewards that require those values. It cannot check store upgrades against a saved store level.
* The stamp card accepts one positive report per quest-stage entry and uses the existing server rank table for the gift. The client still reports the number of stamps, campaign quest completion, soul submissions and combat points. The server cannot independently reconstruct quest results. ZZ Kouryou credit requires GR999. The [ZZ update notes](https://w.atwiki.jp/giurasu/pages/1525.html) also describe a weapon GSR requirement, which the server cannot verify.
* Item and zenny spending in a running client, item ownership for FP trade-ins and the prices in exchanges that send only a point amount need client-side verification. A stored claim record alone cannot confirm delivery to the live inventory.
* The integration tests exercise packet handlers and PostgreSQL. Check the original client's menus and inventory before deploying changes to custom catalogs or earlier game versions.
