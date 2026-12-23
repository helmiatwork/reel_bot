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
