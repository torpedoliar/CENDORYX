import type { TFunction } from 'i18next'
import { shortId, type ApiAuditEvent, type ApiAuditTarget } from '../../lib/api'

/** One trail row as "who did what to which phone" (3-19). An unknown action keeps its code. */
export function auditSentence(e: ApiAuditEvent, t: TFunction, alertName: (type: string, t: TFunction) => string): string {
  const text = (key: string) => (typeof e.details[key] === 'string' ? (e.details[key] as string) : '')
  // A target without a name has been deleted: say so, with what the row still remembers of it.
  const named = (id: string, name: string | undefined, remembered = '') => name
    || (remembered ? t('audit.goneNamed', { name: remembered, id: shortId(id) }) : t('audit.gone', { id: shortId(id) }))
  const targets = e.targets ?? []
  const thing = (type: ApiAuditTarget['type'], id: string, remembered = '') =>
    id ? named(id, targets.find((x) => x.type === type && x.id === id)?.name, remembered) : remembered
  const first = (type: ApiAuditTarget['type'], remembered = '') =>
    thing(type, targets.find((x) => x.type === type)?.id ?? '', remembered)

  const actor = () => {
    if (e.actor_type === 'system') return t('audit.who.system')
    if (e.actor_type === 'cli') return t('audit.who.cli')
    if (e.actor_name) return e.actor_name
    if (e.actor_type === 'admin') return t('audit.who.goneAccount', { name: e.actor_identifier })
    return e.actor_identifier.replace(/^setup-wizard:/, '')
  }

  const command = text('command_type')
  const task = text('action_type')
  const values = {
    actor: actor(),
    device: first('device'),
    group: first('group', text('name')),
    from_group: thing('group', text('from_group_id')),
    to_group: thing('group', text('to_group_id')),
    operator: first('operator', text('employee_id')),
    admin: first('admin', text('target_email') || text('email')),
    name: text('name'),
    package: text('package'),
    version: text('to_version') || text('version_number'),
    count: Number(text('expired_count')) || 0,
    from: text('from'),
    to: text('to'),
    command: command && t('device.cmdType.' + command, { defaultValue: command }),
    task: task && t('instance.centralTasks.actionLabel.' + task, { defaultValue: task }),
    alert: text('alert_type') && alertName(text('alert_type'), t),
    interpolation: { escapeValue: false },
  }

  const key = e.action.replace(/\./g, '_')
  const template = t('audit.sentence.' + key, { defaultValue: '', returnObjects: false, skipInterpolation: true })
  if (!template) return `${values.actor}: ${e.action}`
  let sentence = t('audit.sentence.' + key, values)
  // Name the phone or group even when the sentence itself has no slot for it.
  if (values.device && !template.includes('{{device}}')) sentence += ' ' + t('audit.onDevice', values)
  if (values.group && targets.some((x) => x.type === 'group') && !/\{\{(from_|to_)?group\}\}/.test(template)) sentence += ' ' + t('audit.onGroup', values)
  return sentence
}
