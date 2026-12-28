# DESIGN — Cendoryx "Clean Industrial"

This file is the durable visual contract. Full detail, tokens and component inventory live in [docs/design/design-system.md](docs/design/design-system.md).

## World
Two registers, one voice: **90% calm, 10% industrial**. Warm paper behind clean white cards, graphite primary actions, and safety yellow used only where it carries meaning — active state, factory-floor action, warning LED. Status vocabulary follows ISO 3864 safety signage.

## Non-negotiables
- Safety yellow is a **fill**, never text on white; readable amber is `--safety-ink`.
- Status is always **LED + word**, never colour alone.
- Contrast: WCAG AA in the dashboard, ≥ 7:1 on operator screens.
- Operator screens use **fixed** device colours and do not follow the dashboard theme.
- Motion is mechanical and precise (120–360 ms, `cubic-bezier(0.2,0,0,1)`); no bounce, no decoration; honour reduced motion.
- Destructive actions live in a **hazard zone** with type-to-confirm and a 5-second undo.
- Fonts are **bundled** (Barlow, Barlow Condensed, JetBrains Mono) so air-gapped installs render correctly.

## Shape and layout (v1.1)
- Rounded, from tokens only: tile 8, control 10, card 14, dialog 18 px (`--radius-*` in `web/src/styles/index.css`). Soft shadow only for the active tab (`--shadow-raised`) and floating layers (`--shadow-pop`).
- Quiet borders, generous spacing: cards 16–20 px padding, table rows 56–64 px.
- Icons sit in a tinted tile (`IconTile`); badges are bordered chips; tabs are segmented pills (`tabListCls` / `tabCls`).
- Page titles use normal case (`title-page`); labels and column headers are 13 px normal case (`label-mech`). Main text is never below 13 px.
- Barlow Condensed is for large numbers and the wordmark.
- Monospace only for machine data (serial, IMEI, MAC, IP, package, key, ID, code). Times, counts, battery and names use Barlow.
- A card header is `card-head`: boxed icon, bold title, actions.
- Change the shared component or token, not a single page.

## Surfaces
| Surface | Mode | Notes |
|---|---|---|
| Dashboard (`web/`) | Operate | Dense, familiar, keyboard-first (Ctrl K). |
| Operator agent screens | Operate | Glove-sized targets, scan-first, three-channel feedback. |
| Style tile (`/design`) | Read | Reference of the v1.0 tokens and parts; it inherits the v1.1 tokens. |
| Docs (`docs/`) | Read | Prose-first, tables where comparison matters. |

## Current state
Design system **v1.1** (rounded style, approved by the owner from the notification panel); changelog in the design-system document. All dashboard menus use it; operator agent screens and the kiosk preview keep their own fixed look. Logo is a **placeholder** until final identity work happens. Sample QR codes and released APKs in the mockup are non-functional by design.
