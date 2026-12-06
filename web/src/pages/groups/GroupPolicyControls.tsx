import { useState } from 'react'
import { AlertTriangle, Check, Info, RefreshCw, Rocket, Save, Undo2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button } from '../../components/ui'
import { Modal } from '../../components/Modal'
import type { GroupPolicyHandle, PolicySection } from './useGroupPolicy'

export type TabDirtyControls = {
  dirty: boolean
  canSave: boolean
  saveDraft: () => Promise<boolean>
  discard: () => void
}

export const CLEAN_TAB_CONTROLS: TabDirtyControls = {
  dirty: false,
  canSave: true,
  saveDraft: async () => true,
  discard: () => {},
}

export function OtherDraftBadge({
  storedDraftSections,
  currentSection,
}: {
  storedDraftSections: PolicySection[]
  currentSection: PolicySection
}) {
  const { t } = useTranslation()
  const others = storedDraftSections.filter((s) => s !== currentSection)
  if (others.length === 0) return null
  const labelList = others.map((s) => t('groupHub.tabs.' + s)).join(', ')
  return (
    <Badge tone="warn" data-testid="cross-tab-draft-badge">
      {t('groupHub.otherDraftSections', { sections: labelList })}
    </Badge>
  )
}

export function PublishConfirmModal({
  open,
  onClose,
  onConfirm,
  busy,
  sections,
  groupName,
  deviceCount,
}: {
  open: boolean
  onClose: () => void
  onConfirm: () => void
  busy: boolean
  sections: PolicySection[]
  groupName: string
  deviceCount: number
}) {
  const { t } = useTranslation()
  return (
    <Modal
      open={open}
      onClose={() => { if (!busy) onClose() }}
      closeDisabled={busy}
      title={t('groupHub.publishConfirm.title')}
      footer={
        <>
          <Button size="sm" variant="ghost" disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button size="sm" variant="primary" disabled={busy} onClick={onConfirm}>
            <Rocket className="size-4" />
            {t('groupHub.publishConfirm.confirm')}
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-[13px] text-ink-2">
        <p>{t('groupHub.publishConfirm.intro')}</p>
        <p className="font-mono text-[13px] text-ink-3">
          {t('groupHub.publishConfirm.targetNote', { group: groupName, count: deviceCount })}
        </p>
        <div className="rounded-ctl border border-line bg-sunken px-3.5 py-2.5">
          <p className="font-semibold text-ink">{t('groupHub.publishConfirm.changedSections')}</p>
          {sections.length === 0 ? (
            <p className="mt-1 text-ink-3">{t('groupHub.publishConfirm.noneChanged')}</p>
          ) : (
            <div className="mt-2 flex flex-wrap gap-1.5" data-testid="publish-diff-sections">
              {sections.map((s) => (
                <Badge key={s} tone="warn">{t('groupHub.tabs.' + s)}</Badge>
              ))}
            </div>
          )}
        </div>
      </div>
    </Modal>
  )
}

export function GroupPolicyActionBar({
  section,
  canWrite,
  dirty,
  canSave = true,
  canPublish = true,
  policy,
  groupName,
  deviceCount,
  onDiscard,
  onSaveDraft,
  buildCandidateRules,
  onConfirmPublish,
}: {
  section: PolicySection
  canWrite: boolean
  dirty: boolean
  canSave?: boolean
  canPublish?: boolean
  policy: GroupPolicyHandle
  groupName: string
  deviceCount: number
  onDiscard: () => void
  onSaveDraft: () => Promise<boolean>
  buildCandidateRules: () => Record<string, unknown> | null
  onConfirmPublish: () => Promise<boolean>
}) {
  const { t } = useTranslation()
  const detail = policy.detail
  const [confirmSections, setConfirmSections] = useState<PolicySection[] | null>(null)

  if (!detail) return null

  const openPublishDialog = () => {
    const candidate = dirty ? buildCandidateRules() : policy.rules
    if (!candidate) return
    setConfirmSections(policy.diffAgainstPublished(candidate))
  }

  return (
    <>
      {!canWrite && (
        <div className="flex items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2">
          <Info className="size-4 shrink-0 text-ink-3" />
          <span>{t('groupHub.readOnlyNotice')}</span>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-4 py-3 sm:px-5">
        <div className="flex flex-wrap items-center gap-2">
          {dirty ? (
            <span className="flex items-center gap-2 text-[13px] font-medium text-safety-ink">
              <span className="size-2 rounded-full bg-safety" />
              {t('kiosk.draft')}
            </span>
          ) : detail.has_draft ? (
            <Badge tone="warn">{t('groupHub.draftSavedBadge')}</Badge>
          ) : detail.published_version != null ? (
            <span className="flex items-center gap-1.5 font-mono text-[13px] text-ink-3">
              <Check className="size-3.5 text-ok" />
              {t('kiosk.published', { v: detail.published_version })}
            </span>
          ) : (
            <span className="font-mono text-[13px] text-ink-3">{t('kiosk.neverPublished')}</span>
          )}
          <OtherDraftBadge storedDraftSections={policy.storedDraftSections} currentSection={section} />
        </div>

        {canWrite && (
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={!dirty || policy.busy} onClick={onDiscard}>
              <Undo2 className="size-4" />
              {t('groupHub.discard')}
            </Button>
            <Button size="sm" disabled={!dirty || !canSave || policy.busy} onClick={() => void onSaveDraft()}>
              <Save className="size-4" />
              {t('groupHub.saveDraft')}
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={policy.busy || !canPublish || (!dirty && !detail.has_draft)}
              onClick={openPublishDialog}
            >
              <Rocket className="size-4" />
              {t('groupHub.publish')}
            </Button>
          </div>
        )}
      </div>

      {policy.error && (
        <div role="alert" className="flex flex-wrap items-center gap-2 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
          <AlertTriangle className="size-4 shrink-0" />
          <span>{policy.error}</span>
          {policy.conflict && (
            <Button size="sm" className="ml-auto" onClick={() => void policy.reload()}>
              <RefreshCw className="size-3.5" />
              {t('live.reload')}
            </Button>
          )}
        </div>
      )}

      <PublishConfirmModal
        open={confirmSections !== null}
        onClose={() => setConfirmSections(null)}
        onConfirm={() => {
          void onConfirmPublish().finally(() => setConfirmSections(null))
        }}
        busy={policy.busy}
        sections={confirmSections ?? []}
        groupName={groupName}
        deviceCount={deviceCount}
      />
    </>
  )
}
