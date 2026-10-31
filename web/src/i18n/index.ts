import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'
import { en } from './en'
import { id } from './id'

const KEY = 'cendoryx.lang'
const saved = typeof localStorage !== 'undefined' ? localStorage.getItem(KEY) : null

i18n.use(initReactI18next).init({
  resources: { en: { translation: en }, id: { translation: id } },
  lng: saved === 'id' ? 'id' : 'en',
  fallbackLng: 'en',
  interpolation: { escapeValue: false },
})

i18n.on('languageChanged', (lng) => {
  localStorage.setItem(KEY, lng)
  document.documentElement.lang = lng
})
document.documentElement.lang = i18n.language

export default i18n
