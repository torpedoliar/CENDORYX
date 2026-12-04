import { useTranslation } from 'react-i18next'
import { Segmented } from './ui'

export function LanguageToggle() {
  const { t, i18n } = useTranslation()
  const value: 'id' | 'en' = i18n.language === 'en' ? 'en' : 'id'
  return (
    <div data-testid="language-toggle">
      <Segmented
        size="sm"
        label={t('shell.language')}
        value={value}
        onChange={(lng) => void i18n.changeLanguage(lng)}
        options={[
          { value: 'id', label: 'ID' },
          { value: 'en', label: 'EN' },
        ]}
      />
    </div>
  )
}
