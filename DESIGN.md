# DESIGN — Cendoryx "Clean Industrial"

This file is the durable visual contract. Full detail, tokens and component inventory live in [docs/design/design-system.md](docs/design/design-system.md).

## World
Two registers, one voice: **90% calm, 10% industrial**. Warm paper surfaces, graphite primary actions, and safety yellow used only where it carries meaning — active state, factory-floor action, warning LED. Status vocabulary follows ISO 3864 safety signage.

## Non-negotiables
- Safety yellow is a **fill**, never text on white; readable amber is `--safety-ink`.
- Status is always **LED + word**, never colour alone.
- Contrast: WCAG AA in the dashboard, ≥ 7:1 on operator screens.
- Operator screens use **fixed** device colours and do not follow the dashboard theme.
- Motion is mechanical and precise (120–360 ms, `cubic-bezier(0.2,0,0,1)`); no bounce, no decoration; honour reduced motion.
- Destructive actions live in a **hazard zone** with type-to-confirm and a 5-second undo.
- Fonts are **bundled** (Barlow, Barlow Condensed, JetBrains Mono) so air-gapped installs render correctly.

## Surfaces
| Surface | Mode | Notes |
|---|---|---|
| Dashboard (`web/`) | Operate | Dense, familiar, keyboard-first (Ctrl K). |
| Operator agent screens | Operate | Glove-sized targets, scan-first, three-channel feedback. |
| Style tile (`/design`) | Read | Frozen reference of v1.0; changes bump the changelog. |
| Docs (`docs/`) | Read | Prose-first, tables where comparison matters. |

## Current state
Design system **v1.0 approved**; changelog in the design-system document. Logo is a **placeholder** until final identity work happens. Sample QR codes and released APKs in the mockup are non-functional by design.
