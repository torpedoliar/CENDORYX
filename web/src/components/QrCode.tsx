import { useMemo } from 'react'
import QR from 'qrcode'

/** Offline QR renderer (SVG). Quiet zone of 4 modules per spec. */
export function QrCode({ value, size = 240, className }: { value: string; size?: number; className?: string }) {
  const { path, n } = useMemo(() => {
    const q = QR.create(value, { errorCorrectionLevel: 'M' })
    const m = q.modules
    let d = ''
    for (let y = 0; y < m.size; y++) for (let x = 0; x < m.size; x++) if (m.get(x, y)) d += 'M' + (x + 4) + ' ' + (y + 4) + 'h1v1h-1z'
    return { path: d, n: m.size + 8 }
  }, [value])
  return (
    <svg width={size} height={size} viewBox={`0 0 ${n} ${n}`} shapeRendering="crispEdges" className={className} role="img" aria-label="QR code">
      {/* Fixed dark modules on a fixed white field: the theme's --ink turns light in dark mode,
          which would make the code unscannable even though the background stays white. */}
      <rect width={n} height={n} fill="#fff" />
      <path d={path} fill="#1A1C1E" />
    </svg>
  )
}
