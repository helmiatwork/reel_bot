// Grouping and button rules for the Render queue page. They mirror render_queue.go and the
// /renders routes in productions_api.go; the server still decides every action.

import { isActive } from './productions.js'

const HISTORY = ['done', 'failed', 'cancelled']

// queued keeps the order the server gave (run order) and gets a 1-based position from it.
export function groupRenders(renders, historyStatus = 'all') {
  const g = { running: [], queued: [], history: [] }
  for (const j of renders) {
    if (j.status === 'running') g.running.push(j)
    else if (j.status === 'queued') g.queued.push({ ...j, position: g.queued.length + 1 })
    else if (HISTORY.includes(j.status) && (historyStatus === 'all' || j.status === historyStatus)) g.history.push(j)
  }
  return g
}

export function kindLabel(job, partCount) {
  if (job.kind === 'merge') return { key: 'render_queue.kind_merge' }
  if (job.kind !== 'part') return { key: 'render_queue.kind_full' }
  if (partCount) return { key: 'render_queue.kind_part_of', values: { part: job.part, total: partCount } }
  return { key: 'render_queue.kind_part', values: { part: job.part } }
}

export const canCancel = (job) => isActive(job) && !job.cancel_requested
export const canTop = (job) => job.status === 'queued'
export const canRetry = (job) => job.status === 'failed' || job.status === 'cancelled'
// No retry while the same production has a queued or running job: a second copy would render twice.
export const canRetryHere = (job, activeIds) => canRetry(job) && !activeIds.includes(job.production_id)

// Each job list is merged by id first, so a job seen twice still counts once.
export function mergeJobs(...lists) {
  const seen = new Map()
  for (const list of lists) for (const j of list) if (!seen.has(j.id)) seen.set(j.id, j)
  return [...seen.values()]
}

// The server serves a part's video only for its newest job, so older part jobs have no preview.
export function latestPartJobs(jobs) {
  const latest = new Map()
  for (const j of jobs) {
    if (j.kind !== 'part') continue
    const key = `${j.production_id}:${j.part}`
    if (!latest.has(key) || latest.get(key).id < j.id) latest.set(key, j)
  }
  return latest
}

// The server serves a part's video only from the newest DONE job of that part; a newer failed or queued job does not change that.
export function canPreview(job, jobs) {
  if (job.status !== 'done') return false
  if (job.kind !== 'part') return true
  return latestPartJobs(jobs.filter((j) => j.status === 'done')).get(`${job.production_id}:${job.part}`)?.id === job.id
}

// One row per part 1..partCount: its newest part job (status) and its newest DONE job (preview), null if none.
export function partRows(productionId, partCount, jobs) {
  const latest = latestPartJobs(jobs)
  const done = latestPartJobs(jobs.filter((j) => j.status === 'done'))
  return Array.from({ length: partCount }, (_, i) => {
    const key = `${productionId}:${i + 1}`
    return { part: i + 1, job: latest.get(key) ?? null, done: done.get(key) ?? null }
  })
}

// m:ss from the server's seconds (float); empty when the job has no duration yet.
export function durationLabel(seconds) {
  if (!Number.isFinite(seconds)) return ''
  const total = Math.round(seconds)
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, '0')}`
}

// Productions that have a queued or running job: their progress is worth polling.
export const activeProductionIds = (jobs) => [...new Set(jobs.filter(isActive).map((j) => j.production_id))]

export const sortNewest = (jobs) => [...jobs].sort((a, b) => b.id - a.id)

// Reads offset pages until one comes back short, so no row is cut at the page size.
export async function collectPages(fetchPage, size = 200) {
  const out = []
  for (let offset = 0; ; offset += size) {
    const rows = await fetchPage(offset)
    out.push(...rows)
    if (rows.length < size) return out
  }
}
