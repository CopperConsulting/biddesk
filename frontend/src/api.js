// API client for the biddesk Go backend. The base is '' in production
// (same origin — the Go server serves the built frontend) and the Vite
// dev proxy in development. Every call throws on a non-2xx response so
// the UI can show a clear error state with retry — never silently
// showing sample data.
const base = import.meta.env.VITE_API_URL || ''

async function get(path) {
  const res = await fetch(base + path)
  if (!res.ok) {
    let detail = ''
    try {
      const body = await res.json()
      detail = body.error ? `: ${body.error}` : ''
    } catch { /* keep the status text */ }
    throw new Error(`API ${res.status} ${res.statusText}${detail}`)
  }
  return res.json()
}

async function post(path) {
  const res = await fetch(base + path, { method: 'POST' })
  const body = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new Error(body.error || `API ${res.status} ${res.statusText}`)
  }
  return body
}

export const api = {
  health: () => get('/api/health'),
  bids: () => get('/api/bids'),
  bid: (id) => get(`/api/bids/${encodeURIComponent(id)}`),
  businesses: () => get('/api/businesses'),
  matched: (business) => get(`/api/matched?business=${encodeURIComponent(business)}`),
  deadlines: (days = 14) => get(`/api/deadlines?days=${days}`),
  sources: () => get('/api/sources'),
  sync: () => post('/api/sync'),
  aiSummary: (id) => get(`/api/ai/summary/${encodeURIComponent(id)}`),
  aiRisks: (id) => get(`/api/ai/risks/${encodeURIComponent(id)}`),
  aiDraft: (id) => get(`/api/ai/draft/${encodeURIComponent(id)}`)
}
