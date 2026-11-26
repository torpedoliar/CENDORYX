import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, Eye, Loader2, Square, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel } from '../../components/ui'
import { ApiError, startRemoteSession, stopRemoteSession } from '../../lib/api'

const KIND_H264_CONFIG = 1
const KIND_H264_KEY = 2
const KIND_H264_DELTA = 3
const KIND_JPEG = 4
const KIND_CONTROL = 5

function toWebSocketUrl(base: string, wsPath: string): string {
  const origin = base.startsWith('http://') || base.startsWith('https://')
    ? base.replace(/\/$/, '')
    : window.location.origin + (base === '.' ? '' : base.replace(/\/$/, ''))
  return origin.replace(/^http/, 'ws') + wsPath
}

export function RemoteViewModal({
  base,
  deviceId,
  deviceLabel,
  credentials,
  onClose,
}: {
  base: string
  deviceId: string
  deviceLabel: string
  credentials: RequestCredentials
  onClose: () => void
}) {
  const { t } = useTranslation()
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const sessionRef = useRef<string | null>(null)
  const decoderRef = useRef<VideoDecoder | null>(null)
  const h264ConfigRef = useRef<Uint8Array | null>(null)
  const needKeyRef = useRef(true)
  const decodingJpegRef = useRef(false)
  const stoppedRef = useRef(false)

  const [status, setStatus] = useState<'connecting' | 'live' | 'ended' | 'error'>('connecting')
  const [errMsg, setErrMsg] = useState<string>('')
  const [codec, setCodec] = useState<'h264' | 'jpeg' | null>(null)
  const [stats, setStats] = useState<{ frames: number; latencyMs: number | null; width: number; height: number }>({
    frames: 0,
    latencyMs: null,
    width: 0,
    height: 0,
  })

  useEffect(() => {
    let cancelled = false
    const ac = new AbortController()

    const drawFrameToCanvas = (source: CanvasImageSource, w: number, h: number, latencyMs: number | null) => {
      const canvas = canvasRef.current
      if (!canvas || cancelled) return
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w
        canvas.height = h
      }
      const ctx = canvas.getContext('2d')
      if (ctx) ctx.drawImage(source, 0, 0, w, h)
      setStatus('live')
      setStats((s) => ({ frames: s.frames + 1, latencyMs, width: w, height: h }))
    }

    const ensureH264Decoder = async (): Promise<VideoDecoder | null> => {
      if (decoderRef.current && decoderRef.current.state !== 'closed') return decoderRef.current
      if (typeof VideoDecoder === 'undefined') return null
      try {
        const support = await VideoDecoder.isConfigSupported({
          codec: 'avc1.42E01E',
          optimizeForLatency: true,
        })
        if (!support.supported) return null
        const dec = new VideoDecoder({
          output: (frame) => {
            try {
              drawFrameToCanvas(frame, frame.displayWidth, frame.displayHeight, null)
            } finally {
              frame.close()
            }
          },
          error: (e) => {
            console.warn('WebCodecs decoder error:', e)
          },
        })
        dec.configure({ codec: 'avc1.42E01E', optimizeForLatency: true })
        decoderRef.current = dec
        return dec
      } catch {
        return null
      }
    }

    const run = async () => {
      try {
        const started = await startRemoteSession(base, deviceId, { credentials, signal: ac.signal })
        if (cancelled) {
          void stopRemoteSession(base, deviceId, started.session_id, { credentials })
          return
        }
        sessionRef.current = started.session_id
        const ws = new WebSocket(toWebSocketUrl(base, started.ws_path))
        ws.binaryType = 'arraybuffer'
        wsRef.current = ws

        ws.onmessage = (ev) => {
          if (!(ev.data instanceof ArrayBuffer) || ev.data.byteLength < 14) return
          const dv = new DataView(ev.data, 0, 14)
          if (dv.getUint8(0) !== 1) return
          const kind = dv.getUint8(1)
          const seq = dv.getUint32(2)
          const tsMs = dv.getUint32(6) * 4294967296 + dv.getUint32(10)
          const latencyMs = tsMs > 0 ? Math.max(0, Math.min(30000, Date.now() - tsMs)) : null
          const payload = new Uint8Array(ev.data, 14)

          if (kind === KIND_CONTROL) {
            try {
              const msg = JSON.parse(new TextDecoder().decode(payload)) as { event?: string; codec?: string; reason?: string }
              if (msg.event === 'ready' && (msg.codec === 'h264' || msg.codec === 'jpeg')) {
                setCodec(msg.codec)
              } else if (msg.event === 'stop') {
                setStatus('ended')
                if (msg.reason) setErrMsg(msg.reason)
              }
            } catch {
              // ignore non-JSON control
            }
            return
          }

          if (kind === KIND_H264_CONFIG) {
            h264ConfigRef.current = payload.slice()
            needKeyRef.current = true
            setCodec('h264')
            return
          }

          if (kind === KIND_H264_KEY || kind === KIND_H264_DELTA) {
            if (kind === KIND_H264_DELTA && needKeyRef.current) return
            void ensureH264Decoder().then((dec) => {
              if (!dec || dec.state !== 'configured' || cancelled) return
              let data = payload
              if (kind === KIND_H264_KEY) {
                needKeyRef.current = false
                const cfg = h264ConfigRef.current
                if (cfg && cfg.length > 0) {
                  const combined = new Uint8Array(cfg.length + payload.length)
                  combined.set(cfg, 0)
                  combined.set(payload, cfg.length)
                  data = combined
                }
              }
              try {
                dec.decode(
                  new EncodedVideoChunk({
                    type: kind === KIND_H264_KEY ? 'key' : 'delta',
                    timestamp: seq * 33_333,
                    data,
                  }),
                )
                setStatus('live')
                if (latencyMs !== null) {
                  setStats((s) => ({ ...s, latencyMs }))
                }
              } catch {
                needKeyRef.current = true
              }
            })
            return
          }

          if (kind === KIND_JPEG) {
            setCodec('jpeg')
            if (decodingJpegRef.current) return
            decodingJpegRef.current = true
            const blob = new Blob([payload], { type: 'image/jpeg' })
            void createImageBitmap(blob)
              .then((bmp) => {
                try {
                  drawFrameToCanvas(bmp, bmp.width, bmp.height, latencyMs)
                } finally {
                  bmp.close()
                }
              })
              .catch(() => {})
              .finally(() => {
                decodingJpegRef.current = false
              })
          }
        }

        ws.onerror = () => {
          if (!cancelled && !stoppedRef.current) {
            setStatus('error')
            setErrMsg(t('device.remoteView.error'))
          }
        }

        ws.onclose = () => {
          if (!cancelled) {
            setStatus((prev) => (prev === 'error' ? prev : 'ended'))
          }
        }
      } catch (e) {
        if (cancelled) return
        setStatus('error')
        setErrMsg(e instanceof ApiError ? e.message : t('device.remoteView.error'))
      }
    }

    void run()

    return () => {
      cancelled = true
      ac.abort()
      const sid = sessionRef.current
      if (sid && !stoppedRef.current) {
        stoppedRef.current = true
        void stopRemoteSession(base, deviceId, sid, { credentials }).catch(() => {})
      }
      wsRef.current?.close()
      wsRef.current = null
      if (decoderRef.current && decoderRef.current.state !== 'closed') {
        try { decoderRef.current.close() } catch { /* already closed */ }
      }
      decoderRef.current = null
    }
  }, [base, credentials, deviceId, t])

  const handleStop = () => {
    stoppedRef.current = true
    const sid = sessionRef.current
    if (sid) {
      void stopRemoteSession(base, deviceId, sid, { credentials }).catch(() => {})
    }
    wsRef.current?.close()
    setStatus('ended')
    onClose()
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4" role="dialog" aria-modal="true" aria-label={t('device.remoteView.banner')}>
      <Card className="flex max-h-[92vh] w-full max-w-4xl flex-col overflow-hidden">
        <div className="flex flex-wrap items-center gap-3 border-b border-line bg-danger-soft px-4 py-2.5 text-danger" role="status">
          <Led tone={status === 'live' ? 'danger' : status === 'connecting' ? 'warning' : 'offline'} live={status === 'live'} size={8} />
          <Eye className="size-4 shrink-0" aria-hidden />
          <span className="text-[13px] font-semibold">{t('device.remoteView.banner')}</span>
          <span className="font-mono text-[12px] text-ink-2">{deviceLabel}</span>
          {codec && <Badge tone="neutral">{codec === 'h264' ? 'H.264' : 'JPEG'}</Badge>}
          {stats.latencyMs !== null && (
            <span className="font-mono text-[12px] text-ink-2">{t('device.remoteView.latency', { ms: stats.latencyMs })}</span>
          )}
          <span className="font-mono text-[12px] text-ink-3">{t('device.remoteView.frames', { n: stats.frames })}</span>
          <div className="ml-auto flex items-center gap-2">
            <Button size="sm" variant="danger" onClick={handleStop}>
              <Square className="size-3.5" />{t('device.remoteView.stop')}
            </Button>
            <Button size="sm" onClick={handleStop} aria-label={t('device.remoteView.close')}>
              <X className="size-3.5" />
            </Button>
          </div>
        </div>

        <div className="relative flex min-h-[420px] flex-1 items-center justify-center overflow-auto bg-[#111315] p-4">
          <canvas
            ref={canvasRef}
            data-status={status}
            data-frames={stats.frames}
            data-codec={codec ?? ''}
            className="max-h-[72vh] max-w-full rounded border border-white/10 bg-black object-contain"
          />
          {status === 'connecting' && (
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-black/70 text-[13px] text-white">
              <Loader2 className="size-6 animate-spin" />
              <span>{t('device.remoteView.connecting')}</span>
            </div>
          )}
          {status === 'error' && (
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-black/80 p-6 text-center text-[13px] text-danger">
              <AlertTriangle className="size-6" />
              <span>{errMsg || t('device.remoteView.error')}</span>
            </div>
          )}
          {status === 'ended' && (
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-black/75 p-6 text-center text-[13px] text-white">
              <MechLabel>{t('device.remoteView.ended')}</MechLabel>
              {errMsg && <span className="font-mono text-[12px] text-white/70">{errMsg}</span>}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between border-t border-line bg-surface px-4 py-2 text-[11px] text-ink-3">
          <span>{t('device.remoteView.idleLimit', { m: 5 })}</span>
          {stats.width > 0 && <span className="font-mono">{stats.width}×{stats.height}</span>}
        </div>
      </Card>
    </div>
  )
}
