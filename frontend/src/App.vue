<template>
  <header>
    <h1>biddesk</h1>
    <p>Bidding dashboard — Copper Consulting Agency, Baton Rouge, LA. Nothing here submits a bid or sends an email.</p>
  </header>
  <main>
    <div v-if="demo" class="banner demo">SAMPLE DATA — demo mode (?demo=1). These are not real bids. Remove ?demo=1 to see live data.</div>
    <div v-if="!demo && stale" class="banner stale">Live data is stale — last LaPAC sync: {{ lastSync || 'never' }} (older than 24h or never synced). Run a sync below.</div>
    <div v-if="error" class="banner error">
      Could not load live data: {{ error }}
      <button @click="loadAll" style="margin-left: 1rem">Retry</button>
    </div>

    <div class="card" v-if="!error">
      <div style="display: flex; gap: 1rem; flex-wrap: wrap; align-items: center">
        <label>Business:
          <select v-model="businessId" @change="loadMatched">
            <option v-for="b in businesses" :key="b.id" :value="b.id">{{ b.name }}</option>
          </select>
        </label>
        <button @click="runSync" :disabled="syncing">{{ syncing ? 'Syncing…' : 'Sync LaPAC now' }}</button>
        <span v-if="syncMsg" class="muted">{{ syncMsg }}</span>
        <span class="muted" v-if="health">Bids: {{ health.bids }} · AI: {{ health.ai_provider }} ({{ health.ai_model }}) · Last sync: {{ health.last_sync || 'never' }}</span>
      </div>
    </div>

    <div class="card" v-if="!error">
      <h2>Matched bids — {{ matched.length }}</h2>
      <p class="muted">Ranked by kind/category fit, status, deadline feasibility, and licence/bond gates. Score 0 = excluded (ruled out or past due).</p>
      <table v-if="matched.length">
        <thead><tr><th>Score</th><th>Bid</th><th>Due</th><th>Status</th><th>Why</th></tr></thead>
        <tbody>
          <tr v-for="m in matched" :key="m.bid.id" :class="{ selected: selectedId === m.bid.id }" @click="selectBid(m.bid.id)">
            <td class="score">{{ m.score }}</td>
            <td><strong>{{ m.bid.id }}</strong><br />{{ m.bid.title }}<br /><span class="muted">{{ m.bid.agency }}</span></td>
            <td>{{ fmtDue(m.bid.due) }}</td>
            <td>{{ m.bid.status }}</td>
            <td>{{ m.reason }}</td>
          </tr>
        </tbody>
      </table>
      <p v-else class="muted">No matched bids.</p>
    </div>

    <div class="card" v-if="selected">
      <h2>Bid detail — {{ selected.id }}</h2>
      <p><strong>{{ selected.title }}</strong><br />{{ selected.agency }} · {{ selected.kind }} · {{ selected.status }} · Due {{ fmtDue(selected.due) }}</p>
      <p>{{ selected.notes }}</p>
      <div class="tabs">
        <button :class="{ active: aiTab === 'summary' }" @click="loadAi('summary')">AI summary</button>
        <button :class="{ active: aiTab === 'risks' }" @click="loadAi('risks')">AI risks</button>
        <button :class="{ active: aiTab === 'draft' }" @click="loadAi('draft')">Supplier draft</button>
      </div>
      <div v-if="aiLoading" class="muted">Loading AI output…</div>
      <div v-if="aiError" class="banner error">AI request failed: {{ aiError }} <button @click="loadAi(aiTab)">Retry</button></div>
      <div v-if="ai">
        <div class="ai-label">{{ ai.label }}</div>
        <p class="muted">{{ ai.mode }}<span v-if="ai.notice"> · {{ ai.notice }}</span></p>
        <pre v-if="aiTab === 'summary'">{{ ai.summary }}</pre>
        <div v-if="aiTab === 'risks'">
          <div v-for="r in ai.risks" :key="r.flag" class="risk"><strong>{{ r.flag }}</strong><br />{{ r.evidence }}</div>
          <p v-if="!ai.risks || !ai.risks.length" class="muted">No risks flagged by the rules check — still verify the bid doc and a supplier price before chasing.</p>
        </div>
        <pre v-if="aiTab === 'draft'">{{ ai.draft }}</pre>
      </div>
    </div>

    <div class="card" v-if="!error">
      <h2>Deadlines — next 14 days</h2>
      <table v-if="deadlines.length">
        <thead><tr><th>Due</th><th>Bid</th><th>Status</th></tr></thead>
        <tbody>
          <tr v-for="b in deadlines" :key="b.id" @click="selectBid(b.id)">
            <td>{{ fmtDue(b.due) }}</td>
            <td><strong>{{ b.id }}</strong> {{ b.title }}</td>
            <td>{{ b.status }}</td>
          </tr>
        </tbody>
      </table>
      <p v-else class="muted">No bids due in the next 14 days.</p>
    </div>

    <div class="card" v-if="sources.length">
      <h2>Sources</h2>
      <ul>
        <li v-for="s in sources" :key="s.portal"><strong>{{ s.portal }}</strong> — {{ s.live ? 'live' : 'import-only' }}: {{ s.method }} ({{ s.needs }})</li>
      </ul>
    </div>
  </main>
</template>

<script setup>
import { ref, onMounted } from 'vue'
import { api } from './api.js'
import { demoBids } from './demo.js'

const demo = new URLSearchParams(window.location.search).get('demo') === '1'
const error = ref('')
const stale = ref(false)
const lastSync = ref('')
const health = ref(null)
const businesses = ref([])
const businessId = ref('copper-consulting-agency')
const matched = ref([])
const deadlines = ref([])
const sources = ref([])
const selectedId = ref('')
const selected = ref(null)
const aiTab = ref('summary')
const ai = ref(null)
const aiLoading = ref(false)
const aiError = ref('')
const syncing = ref(false)
const syncMsg = ref('')

function fmtDue(due) {
  if (!due) return 'no due date on record'
  const d = new Date(due)
  if (isNaN(d)) return due
  const days = Math.round((d - new Date()) / 86400000)
  return `${d.toLocaleString()} (${days < 0 ? `${-days}d ago` : days === 0 ? 'today' : `in ${days}d`})`
}

async function loadAll() {
  error.value = ''
  if (demo) {
    // Explicit demo mode only: bundled sample data behind the banner.
    businesses.value = [{ id: 'copper-consulting-agency', name: 'Copper Consulting Agency (demo)' }]
    matched.value = demoBids.map((b) => ({ bid: b, score: 50, reason: 'SAMPLE data — demo mode only' }))
    deadlines.value = demoBids
    sources.value = []
    stale.value = false
    return
  }
  try {
    const [h, biz, m, dl, src] = await Promise.all([
      api.health(), api.businesses(), api.matched(businessId.value), api.deadlines(14), api.sources()
    ])
    health.value = h
    stale.value = !!h.stale
    lastSync.value = h.last_sync || ''
    businesses.value = biz.businesses
    if (!businesses.value.find((b) => b.id === businessId.value)) businessId.value = businesses.value[0]?.id
    matched.value = m.matched
    deadlines.value = dl.bids
    sources.value = src.sources
  } catch (e) {
    // Real mode: a failed API call shows a clear error with retry —
    // it never silently shows sample data.
    error.value = e.message
  }
}

async function loadMatched() {
  if (demo) return
  try {
    const m = await api.matched(businessId.value)
    matched.value = m.matched
  } catch (e) { error.value = e.message }
}

async function runSync() {
  syncing.value = true
  syncMsg.value = ''
  try {
    const r = await api.sync()
    syncMsg.value = `Sync OK: fetched ${r.sync.fetched}, added ${r.sync.added}, skipped ${r.sync.skipped}.`
    await loadAll()
  } catch (e) { syncMsg.value = `Sync failed: ${e.message}` }
  syncing.value = false
}

async function selectBid(id) {
  selectedId.value = id
  const found = [...matched.value.map((m) => m.bid), ...deadlines.value].find((b) => b.id === id)
  selected.value = found || null
  ai.value = null
  aiError.value = ''
  if (selected.value) await loadAi('summary')
}

async function loadAi(tab) {
  if (!selected.value) return
  aiTab.value = tab
  aiLoading.value = true
  aiError.value = ''
  ai.value = null
  try {
    if (tab === 'summary') ai.value = await api.aiSummary(selected.value.id)
    else if (tab === 'risks') ai.value = await api.aiRisks(selected.value.id)
    else ai.value = await api.aiDraft(selected.value.id)
  } catch (e) { aiError.value = e.message }
  aiLoading.value = false
}

onMounted(loadAll)
</script>
