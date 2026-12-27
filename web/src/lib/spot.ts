/**
 * Scrolls to, focuses and outlines the thing a notification pointed at. It waits, because the
 * destination page usually has to load it first.
 */
// Cards above often finish loading after the target and push it off screen, so follow the
// layout for a moment, until the user takes over.
function keepInView(el: HTMLElement) {
  const align = () => el.scrollIntoView({ block: el.offsetHeight > window.innerHeight / 2 ? 'start' : 'center' })
  const inputs = ['wheel', 'touchstart', 'pointerdown', 'keydown']
  const layout = new ResizeObserver(align)
  const stop = () => {
    layout.disconnect()
    inputs.forEach((type) => window.removeEventListener(type, stop))
  }
  inputs.forEach((type) => window.addEventListener(type, stop, { passive: true }))
  window.setTimeout(stop, 3000)
  align()
  layout.observe(el.closest('main')?.firstElementChild ?? document.body)
}

export function spotlight(names: string[], waitMs = 8000): void {
  const find = () => names.map((n) => document.querySelector<HTMLElement>(`[data-spot="${n}"]`)).find(Boolean)
  const observer = new MutationObserver(() => hit())
  const giveUp = window.setTimeout(() => observer.disconnect(), waitMs)
  function hit() {
    const el = find()
    if (!el) return false
    observer.disconnect()
    window.clearTimeout(giveUp)
    el.classList.add('spot')
    if (!el.hasAttribute('tabindex')) el.setAttribute('tabindex', '-1')
    el.focus({ preventScroll: true })
    keepInView(el)
    window.setTimeout(() => el.classList.remove('spot'), 4000)
    return true
  }
  // One frame for the route change, so the page being left is not the one highlighted.
  requestAnimationFrame(() => {
    if (!hit()) observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['data-spot'] })
  })
}
