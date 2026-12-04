import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'
import { en } from './en'
import { id } from './id'

const KEY = 'cendoryx.lang'
const saved = typeof localStorage !== 'undefined' ? localStorage.getItem(KEY) : null
const initial = saved === 'en' || saved === 'id' ? saved : 'id'

i18n.use(initReactI18next).init({
  resources: { en: { translation: en }, id: { translation: id } },
  lng: initial,
  fallbackLng: 'id',
  interpolation: { escapeValue: false },
})

i18n.on('languageChanged', (lng) => {
  if (typeof localStorage !== 'undefined') localStorage.setItem(KEY, lng)
  if (typeof document !== 'undefined') document.documentElement.lang = lng
})
if (typeof document !== 'undefined') document.documentElement.lang = i18n.language

export default i18n
