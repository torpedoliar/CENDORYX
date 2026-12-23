import { Link } from '@tanstack/react-router'
import { cx } from './ui'

export type SectionTabItem = {
  to: string
  label: string
  search?: Record<string, string>
  active: boolean
}

export function SectionTabs({ label, items }: { label: string; items: SectionTabItem[] }) {
  return (
    <div className="border-b border-line px-4 sm:px-6">
      <nav aria-label={label} className="-mb-px flex max-w-full gap-1 overflow-x-auto">
        {items.map((item) => (
          <Link
            key={item.to + (item.search ? JSON.stringify(item.search) : '')}
            to={item.to}
            search={item.search}
            aria-current={item.active ? 'page' : undefined}
            className={cx(
              'relative flex h-10 shrink-0 items-center px-3 text-[14px] whitespace-nowrap transition-colors duration-[120ms]',
              item.active ? 'font-semibold text-ink' : 'text-ink-3 hover:text-ink',
            )}
          >
            {item.label}
            {item.active && <span aria-hidden="true" className="absolute inset-x-1 bottom-0 h-[3px] rounded-t-full bg-safety" />}
          </Link>
        ))}
      </nav>
    </div>
  )
}
