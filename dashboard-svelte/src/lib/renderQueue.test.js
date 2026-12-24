import { test } from 'node:test'
import assert from 'node:assert/strict'
import { activeProductionIds, canCancel, canPreview, canRetry, canRetryHere, canTop, collectPages, durationLabel, groupRenders, kindLabel, latestPartJobs, mergeJobs, partRows, sortNewest } from './renderQueue.js'

// Mirrors render_queue.go: queued jobs come back in run order, every other status newest first.

test('groupRenders splits running, queued and history and numbers the queue from 1 in the order given', () => {
  const renders = [
    { id: 5, status: 'done' },
    { id: 4, status: 'running' },
    { id: 3, status: 'queued' },
    { id: 2, status: 'cancelled' },
    { id: 1, status: 'queued' },
    { id: 0, status: 'failed' }
  ]
  const g = groupRenders(renders)
  assert.deepEqual(g.running.map((j) => j.id), [4])
  assert.deepEqual(g.queued.map((j) => [j.id, j.position]), [[3, 1], [1, 2]])
  assert.deepEqual(g.history.map((j) => j.id), [5, 2, 0])
})

test('groupRenders keeps only one history status when a filter is given', () => {
  const renders = [{ id: 3, status: 'failed' }, { id: 2, status: 'done' }, { id: 1, status: 'failed' }]
  assert.deepEqual(groupRenders(renders, 'failed').history.map((j) => j.id), [3, 1])
  assert.deepEqual(groupRenders(renders, 'cancelled').history, [])
  assert.deepEqual(groupRenders(renders, 'all').history.map((j) => j.id), [3, 2, 1])
})

test('kindLabel names full and merge jobs and numbers a part against the production part count', () => {
  assert.deepEqual(kindLabel({ kind: 'full', part: 0 }), { key: 'render_queue.kind_full' })
  assert.deepEqual(kindLabel({ kind: 'merge', part: 0 }), { key: 'render_queue.kind_merge' })
  assert.deepEqual(kindLabel({ kind: 'part', part: 3 }, 10), { key: 'render_queue.kind_part_of', values: { part: 3, total: 10 } })
  assert.deepEqual(kindLabel({ kind: 'part', part: 3 }), { key: 'render_queue.kind_part', values: { part: 3 } })
})

test('canCancel is true for queued or running jobs that are not already cancelling', () => {
  assert.equal(canCancel({ status: 'queued', cancel_requested: false }), true)
  assert.equal(canCancel({ status: 'running', cancel_requested: false }), true)
  assert.equal(canCancel({ status: 'running', cancel_requested: true }), false)
  for (const status of ['done', 'failed', 'cancelled']) assert.equal(canCancel({ status, cancel_requested: false }), false, status)
})

test('canTop is true only for queued jobs and canRetry only for failed or cancelled jobs', () => {
  assert.equal(canTop({ status: 'queued' }), true)
  for (const status of ['running', 'done', 'failed', 'cancelled']) assert.equal(canTop({ status }), false, status)
  assert.equal(canRetry({ status: 'failed' }), true)
  assert.equal(canRetry({ status: 'cancelled' }), true)
  for (const status of ['queued', 'running', 'done']) assert.equal(canRetry({ status }), false, status)
})

test('canPreview is true for done full and merge jobs', () => {
  assert.equal(canPreview({ id: 1, status: 'done', kind: 'full', production_id: 1, part: 0 }, []), true)
  assert.equal(canPreview({ id: 2, status: 'done', kind: 'merge', production_id: 1, part: 0 }, []), true)
  assert.equal(canPreview({ id: 3, status: 'failed', kind: 'full', production_id: 1, part: 0 }, []), false)
})

test('canPreview for a part is true only for the newest DONE job of that part, so a newer failed or queued job does not hide it', () => {
  const done = { id: 7, status: 'done', kind: 'part', production_id: 2, part: 3 }
  const failed = { id: 9, status: 'failed', kind: 'part', production_id: 2, part: 3 }
  const queued = { id: 12, status: 'queued', kind: 'part', production_id: 2, part: 3 }
  const newestDone = { id: 11, status: 'done', kind: 'part', production_id: 2, part: 3 }
  assert.equal(canPreview(done, [done, failed]), true)
  assert.equal(canPreview(failed, [done, failed]), false)
  assert.equal(canPreview(done, [done, failed, queued]), true)
  assert.equal(canPreview(done, [done, newestDone]), false)
  assert.equal(canPreview(newestDone, [done, newestDone, failed]), true)
})
test('latestPartJobs maps production and part to its newest part job and ignores full and merge jobs', () => {
  const jobs = [
    { id: 4, status: 'failed', kind: 'part', production_id: 1, part: 2 },
    { id: 6, status: 'done', kind: 'part', production_id: 1, part: 2 },
    { id: 8, status: 'done', kind: 'full', production_id: 1, part: 0 },
    { id: 9, status: 'queued', kind: 'part', production_id: 1, part: 5 }
  ]
  const latest = latestPartJobs(jobs)
  assert.equal(latest.get('1:2').id, 6)
  assert.equal(latest.get('1:5').id, 9)
  assert.equal(latest.has('1:0'), false)
})

test('mergeJobs joins lists without repeating a job id', () => {
  assert.deepEqual(mergeJobs([{ id: 2 }, { id: 1 }], [{ id: 2 }, { id: 3 }]).map((j) => j.id), [2, 1, 3])
})

test('partRows gives one row per part with its newest part job, and none for a production without parts', () => {
  assert.deepEqual(partRows(1, 0, []), [])
  const jobs = [
    { id: 4, status: 'failed', kind: 'part', production_id: 1, part: 2 },
    { id: 5, status: 'done', kind: 'full', production_id: 1, part: 0 },
    { id: 6, status: 'done', kind: 'part', production_id: 1, part: 2 },
    { id: 7, status: 'done', kind: 'part', production_id: 9, part: 1 }
  ]
  const rows = partRows(1, 3, jobs)
  assert.deepEqual(rows.map((r) => r.part), [1, 2, 3])
  assert.equal(rows[0].job, null)
  assert.equal(rows[1].job.id, 6)
  assert.equal(rows[2].job, null)
  assert.equal(partRows(9, 1, jobs)[0].job.id, 7)
})


test('durationLabel shows m:ss and nothing for a missing or non-finite duration', () => {
  assert.equal(durationLabel(null), '')
  assert.equal(durationLabel(undefined), '')
  assert.equal(durationLabel(Number.NaN), '')
  assert.equal(durationLabel(0), '0:00')
  assert.equal(durationLabel(75.4), '1:15')
  assert.equal(durationLabel(3600), '60:00')
})

test('activeProductionIds lists each production with a queued or running job once', () => {
  const jobs = [
    { id: 1, production_id: 4, status: 'queued' },
    { id: 2, production_id: 4, status: 'running' },
    { id: 3, production_id: 5, status: 'done' },
    { id: 4, production_id: 6, status: 'queued' }
  ]
  assert.deepEqual(activeProductionIds(jobs), [4, 6])
  assert.deepEqual(activeProductionIds([]), [])
})

test('canRetryHere hides retry while the production still has a queued or running job', () => {
  const failed = { id: 3, production_id: 4, status: 'failed' }
  assert.equal(canRetryHere(failed, []), true)
  assert.equal(canRetryHere(failed, [4]), false)
  assert.equal(canRetryHere(failed, [5]), true)
  assert.equal(canRetryHere({ id: 2, production_id: 4, status: 'done' }, []), false)
})

test('sortNewest orders jobs by id, newest first, and leaves the input as it was', () => {
  const input = [{ id: 2 }, { id: 9 }, { id: 5 }]
  assert.deepEqual(sortNewest(input).map((j) => j.id), [9, 5, 2])
  assert.deepEqual(input.map((j) => j.id), [2, 9, 5])
})

test('collectPages reads offset pages until a short page and keeps every row', async () => {
  const rows = Array.from({ length: 403 }, (_, i) => ({ id: i + 1 }))
  const offsets = []
  const all = await collectPages(async (offset) => { offsets.push(offset); return rows.slice(offset, offset + 200) }, 200)
  assert.equal(all.length, 403)
  assert.deepEqual(offsets, [0, 200, 400])
})

test('collectPages makes one call when the first page is empty', async () => {
  let calls = 0
  assert.deepEqual(await collectPages(async () => { calls++; return [] }, 200), [])
  assert.equal(calls, 1)
})

test('partRows keeps the newest done job for preview while a newer one is queued', () => {
  const jobs = [
    { id: 12, status: 'queued', kind: 'part', production_id: 1, part: 1 },
    { id: 7, status: 'done', kind: 'part', production_id: 1, part: 1 }
  ]
  const [row] = partRows(1, 1, jobs)
  assert.equal(row.job.id, 12)
  assert.equal(row.done.id, 7)
})
