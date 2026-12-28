/** Motion tokens — "mechanical & precise". See docs/design/design-system.md §7 */
export const snap = [0.2, 0, 0, 1] as const

export const dur = {
  instant: 0.12,
  quick: 0.16,
  base: 0.2,
  counter: 0.36,
} as const

/** Dialogs and popovers: a short rise, no bounce. */
export const rise = {
  initial: { opacity: 0, y: 8, scale: 0.98 },
  animate: { opacity: 1, y: 0, scale: 1 },
  exit: { opacity: 0, y: 8, scale: 0.98 },
  transition: { duration: dur.base, ease: snap },
} as const
