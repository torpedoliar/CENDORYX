import { Link } from '@tanstack/react-router'
import { tabCls, tabListCls } from './ui'

export type SectionTabItem = {
  to: string
  label: string
  search?: Record<string, string>
  active: boolean
}

export function SectionTabs({ label, items }: { label: string; items: SectionTabItem[] }) {
  return (
    <div className="px-4 pt-1 sm:px-6">
      <nav aria-label={label} className={tabListCls}>
        {items.map((item) => (
          <Link
            key={item.to + (item.search ? JSON.stringify(item.search) : '')}
            to={item.to}
            search={item.search}
            aria-current={item.active ? 'page' : undefined}
            className={tabCls(item.active)}
          >
            {item.label}
          </Link>
        ))}
      </nav>
    </div>
  )
}
