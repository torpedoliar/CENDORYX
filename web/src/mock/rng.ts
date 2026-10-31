/** Deterministic PRNG (mulberry32) — same mock data on every load. */
export function rng(seed: number) {
  let a = seed >>> 0
  const next = () => {
    a = (a + 0x6d2b79f5) | 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
  const int = (min: number, max: number) => Math.floor(next() * (max - min + 1)) + min
  const pick = <T,>(arr: readonly T[]): T => arr[Math.floor(next() * arr.length)]
  const chance = (p: number) => next() < p
  const weighted = <T,>(items: readonly (readonly [T, number])[]): T => {
    const total = items.reduce((s, [, w]) => s + w, 0)
    let r = next() * total
    for (const [v, w] of items) {
      if ((r -= w) <= 0) return v
    }
    return items[items.length - 1][0]
  }
  return { next, int, pick, chance, weighted }
}
