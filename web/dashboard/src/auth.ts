import axios from 'axios'

const TOKEN_STORAGE_KEY = 'ai_gateway_dashboard_token'
export const AUTH_REQUIRED_EVENT = 'gateway-dashboard-auth-required'

let initialized = false

export function getDashboardToken(): string {
  return sessionStorage.getItem(TOKEN_STORAGE_KEY) || ''
}

export function applyDashboardToken(token: string) {
  const value = token.trim()
  if (value) {
    axios.defaults.headers.common.Authorization = `Bearer ${value}`
  } else {
    delete axios.defaults.headers.common.Authorization
  }
}

export function setDashboardToken(token: string) {
  const value = token.trim()
  if (value) {
    sessionStorage.setItem(TOKEN_STORAGE_KEY, value)
  } else {
    sessionStorage.removeItem(TOKEN_STORAGE_KEY)
  }
  applyDashboardToken(value)
}

export function clearDashboardToken() {
  sessionStorage.removeItem(TOKEN_STORAGE_KEY)
  applyDashboardToken('')
}

export function initDashboardAuth() {
  if (initialized) {
    return
  }
  initialized = true
  applyDashboardToken(getDashboardToken())
  axios.interceptors.response.use(
    (response) => response,
    (error) => {
      if (error?.response?.status === 401 && getDashboardToken()) {
        clearDashboardToken()
        window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT))
      }
      return Promise.reject(error)
    },
  )
}
