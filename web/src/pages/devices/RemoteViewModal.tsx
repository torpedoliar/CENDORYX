import { type FormEvent, type PointerEvent as ReactPointerEvent, useEffect, useRef, useState } from 'react'
import { AlertTriangle, ArrowLeft, Eye, Home, Layers, Loader2, Send, Square, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel } from '../../components/ui'
import { startRemoteSession, stopRemoteSession } from '../../lib/api'
import { formatRemoteStopReason, formatUserError } from '../../lib/errors'

const KIND_H264_CONFIG = 1
const KIND_H264_KEY = 2
const KIND_H264_DELTA = 3
const KIND_JPEG = 4
const KIND_CONTROL = 5
const KIND_INPUT = 6
const TAP_THRESHOLD_NORM = 0.015

function encodeInputFrame(seq: number, tsMs: number, payloadObj: Record<string, unknown>): ArrayBuffer {
  const body = new TextEncoder().encode(JSON.stringify(payloadObj))
  const buf = new ArrayBuffer(14 + body.length)
  const dv = new DataView(buf)
  dv.setUint8(0, 1)
  dv.setUint8(1, KIND_INPUT)
  dv.setUint32(2, seq >>> 0)
  dv.setUint32(6, Math.floor(tsMs / 4294967296))
  dv.setUint32(10, tsMs >>> 0)
  new Uint8Array(buf, 14).set(body)
  return buf
}

function clampUnit(v: number): number {
  if (!Number.isFinite(v)) return 0
  return Math.max(0, Math.min(1, v))
}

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
  controlAvailable = false,
  credentials,
  onClose,
}: {
  base: string
  deviceId: string
  deviceLabel: string
  controlAvailable?: boolean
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
  const inputSeqRef = useRef(1)
  const downPosRef = useRef<{ x: number; y: number } | null>(null)

  const [status, setStatus] = useState<'connecting' | 'live' | 'ended' | 'error'>('connecting')
  const [errMsg, setErrMsg] = useState<string>('')
  const [inputNotice, setInputNotice] = useState<string>('')
  const [textDraft, setTextDraft] = useState<string>('')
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
                if (msg.reason) setErrMsg(formatRemoteStopReason(msg.reason, t))
              } else if (msg.event === 'input_rejected') {
                setInputNotice(t('device.remoteView.inputRejected'))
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
        setErrMsg(formatUserError(e, t, 'device.remoteView.error'))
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

  const canControl = status === 'live' && controlAvailable

  const sendInput = (payloadObj: Record<string, unknown>) => {
    const ws = wsRef.current
    if (!canControl || !ws || ws.readyState !== WebSocket.OPEN) return
    setInputNotice('')
    const seq = inputSeqRef.current++
    ws.send(encodeInputFrame(seq, Date.now(), payloadObj))
  }

  const pointerNorm = (e: ReactPointerEvent<HTMLCanvasElement>) => {
    const rect = e.currentTarget.getBoundingClientRect()
    if (rect.width <= 0 || rect.height <= 0) return { x: 0.5, y: 0.5 }
    return {
      x: clampUnit((e.clientX - rect.left) / rect.width),
      y: clampUnit((e.clientY - rect.top) / rect.height),
    }
  }

  const onCanvasPointerDown = (e: ReactPointerEvent<HTMLCanvasElement>) => {
    if (!canControl || e.button !== 0) return
    e.currentTarget.setPointerCapture(e.pointerId)
    downPosRef.current = pointerNorm(e)
  }

  const onCanvasPointerUp = (e: ReactPointerEvent<HTMLCanvasElement>) => {
    const start = downPosRef.current
    downPosRef.current = null
    if (!start || !canControl) return
    const end = pointerNorm(e)
    if (Math.hypot(end.x - start.x, end.y - start.y) < TAP_THRESHOLD_NORM) {
      sendInput({ op: 'tap', x: end.x, y: end.y })
    } else {
      sendInput({ op: 'swipe', x1: start.x, y1: start.y, x2: end.x, y2: end.y, duration_ms: 250 })
    }
  }

  const onSendText = (e: FormEvent) => {
    e.preventDefault()
    if (!canControl) return
    sendInput({ op: 'text', text: textDraft })
  }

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
          {controlAvailable && <Badge tone="ok">{t('device.remoteView.controlAvailable')}</Badge>}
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

        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-surface px-4 py-2">
          <Button size="sm" disabled={!canControl} data-testid="remote-nav-back" onClick={() => sendInput({ op: 'action', action: 'back' })}>
            <ArrowLeft className="size-3.5" />{t('device.remoteView.back')}
          </Button>
          <Button size="sm" disabled={!canControl} data-testid="remote-nav-home" onClick={() => sendInput({ op: 'action', action: 'home' })}>
            <Home className="size-3.5" />{t('device.remoteView.home')}
          </Button>
          <Button size="sm" disabled={!canControl} data-testid="remote-nav-recents" onClick={() => sendInput({ op: 'action', action: 'recents' })}>
            <Layers className="size-3.5" />{t('device.remoteView.recents')}
          </Button>
          <form onSubmit={onSendText} className="ml-auto flex min-w-[240px] flex-1 items-center gap-2 sm:max-w-md">
            <input
              type="text"
              value={textDraft}
              onChange={(e) => setTextDraft(e.target.value)}
              disabled={!canControl}
              maxLength={500}
              data-testid="remote-text-input"
              placeholder={t('device.remoteView.textPlaceholder')}
              className="h-8 w-full rounded-ctl border border-line-strong bg-surface px-2.5 font-mono text-[12px] text-ink outline-none focus:border-ink disabled:opacity-50"
            />
            <Button type="submit" size="sm" variant="primary" disabled={!canControl} data-testid="remote-text-send">
              <Send className="size-3.5" />{t('device.remoteView.sendText')}
            </Button>
          </form>
        </div>

        <div className="relative flex min-h-[360px] flex-1 items-center justify-center overflow-auto bg-[#111315] p-4">
          <canvas
            ref={canvasRef}
            data-status={status}
            data-frames={stats.frames}
            data-codec={codec ?? ''}
            onPointerDown={onCanvasPointerDown}
            onPointerUp={onCanvasPointerUp}
            onPointerCancel={() => { downPosRef.current = null }}
            className={`h-auto w-auto max-h-[62vh] max-w-full rounded border border-white/10 bg-black touch-none select-none ${canControl ? 'cursor-crosshair' : ''}`}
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
              <span className="whitespace-pre-line">{errMsg || t('device.remoteView.error')}</span>
            </div>
          )}
          {status === 'ended' && (
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-black/75 p-6 text-center text-[13px] text-white">
              <MechLabel>{t('device.remoteView.ended')}</MechLabel>
              {errMsg && <span className="text-[12px] whitespace-pre-line text-white/70">{errMsg}</span>}
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line bg-surface px-4 py-2 text-[11px] text-ink-3">
          <span>
            {inputNotice
              ? inputNotice
              : controlAvailable
                ? `${t('device.remoteView.inputHint')} · ${t('device.remoteView.idleLimit', { m: 5 })}`
                : `${t('device.remoteView.viewOnly')} · ${t('device.remoteView.idleLimit', { m: 5 })}`}
          </span>
          {stats.width > 0 && <span className="font-mono">{stats.width}×{stats.height}</span>}
        </div>
      </Card>
    </div>
  )
}
