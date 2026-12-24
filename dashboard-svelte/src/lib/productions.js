// Button and polling rules for the Productions page. They mirror the backend checks in
// productions.go (ApproveProduction) and render.go (EnqueueRender); the server still decides.

const ACTIVE = ['queued', 'running']

export const canApprove = (p) => (p.status === 'draft' || p.status === 'review') && !p.archived

export const isActive = (job) => ACTIVE.includes(job.status)

export const hasActiveJob = (jobs) => jobs.some(isActive)

export const jobsFor = (renders, productionId) => renders.filter((j) => j.production_id === productionId)

// A second queue entry would render the same production twice, so the button waits for the first one.
export const canRender = (p, jobs) =>
  ['approved', 'rendered', 'failed'].includes(p.status) && !p.archived && !hasActiveJob(jobs)

export const canWatch = (p) => p.status === 'rendered'

// part_count is typed by the user: whole base-10 digits only, 0 to 100 (productions.go maxParts).
export function parsePartCount(text) {
  const s = String(text).trim()
  if (!/^\d{1,3}$/.test(s)) return null
  const n = Number(s)
  return n <= 100 ? n : null
}

// The part numbers a render request may carry: unique, ascending, inside 1..partCount.
export const selectedParts = (parts, partCount) =>
  [...new Set(parts)].filter((n) => Number.isInteger(n) && n >= 1 && n <= partCount).sort((a, b) => a - b)
