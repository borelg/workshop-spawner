# Design refresh (T13)

Direction: **calm mission control for workshops**. The dashboard is something you glance at
between tasks, so state must read instantly and the chrome must stay out of the way.

## Rules

- **Color is information.** Brand orange (`--brand` `#E95420`) appears on the brand mark only;
  its AA-safe shade (`--brand-strong`) fills the one primary action per view (Spawn workshop,
  Save, Start/Launch, Update opencode when outdated on a running workshop). Green / amber / red /
  gray mean running / attention / danger / idle and nothing else. Each state hue has an `-ink`
  variant for text so dots stay vivid while text passes WCAG AA.
- **Quiet chrome.** 1px rules, no vertical borders, no shadows except overlays (modal, toast).
  Radius 6px for controls, 10px for panels. 8px spacing scale. Max width 1280px.
- **Type.** System UI stack; scale 12/13/14/16/20/28; sentence case everywhere (no all-caps
  labels); `tabular-nums` for every number; monospace only for paths, versions and branches.
  Nothing below 12px.
- **Motion answers actions.** 150ms ease-out on hover/press/focus, job-step dots and
  progress bars. No entrance staggers, ambient pulses or shimmer. `prefers-reduced-motion`
  turns all of it off.

## The one memorable element: the fleet strip

One panel replaces the four identical KPI cards: the total workshop count, a segmented bar
showing the running / stopped / not-launched distribution, and a legend whose entries *are*
the status filters (`aria-pressed`, counts, URL-synced). An "attention" counter (outdated
opencode + orphans) sits at the end, amber only when non-zero.

```
┌──────────────────────────────────────────────────────────────────────┐
│ 4 workshops  ██████████████████████▌▓▓▓▓▓▓▓▓▓▓▓▌░░░░░░░░░░░░░░░░░░░ │
│              ● Running 2  ● Stopped 1  ● Not launched 1   ● 3 need attention │
└──────────────────────────────────────────────────────────────────────┘
```

## Table

Sentence-case 12px headers, sticky; status as dot + word rather than pills; thin neutral
meters with tabular values; hover tints the row. Below 760px the table becomes a card list
(`data-label` on each cell supplies the field name; the header row, and with it column
sorting, is hidden at that width).

## Accessibility (U7)

- Live regions: job steps (`#job-panel`, `#change-panel`), the jobs count, and toasts. Error
  toasts get `role="alert"` (assertive); others stay polite.
- While a modal or the jobs panel is open, `header` and `#main` are `inert`.
- Focus ring: 2px `--focus` outline (blue, not brand orange) on every interactive element.
- Toasts: `width: min(440px, 100vw - 32px)`.

## Contrast spot-checks (WCAG 2.x)

Text tokens against `--bg`, `--panel` and `--panel-2`, plus badge text on its tint and white on
the primary button:

| Theme | Lowest pair | Ratio |
| --- | --- | --- |
| Light | `--placeholder` on `--panel-2` | 4.8:1 |
| Dark | `--placeholder` on `--panel-2` | 5.0:1 |
| Both | white on `--brand-strong` / hover | 5.0:1 / 6.4:1 |

## Self-critique against generic-dashboard defaults

- No four-card KPI grid, no gradient backgrounds, no glow dots, no pill soup.
- No orange used as a generic accent (links, focus, active nav, meters are neutral or blue).
- Remaining sameness risk: settings/spawn are still stacked panels; acceptable for forms.
