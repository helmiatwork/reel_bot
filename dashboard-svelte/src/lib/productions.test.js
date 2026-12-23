import { test } from 'node:test'
import assert from 'node:assert/strict'
import { canApprove, canRender, canWatch, hasActiveJob, isActive, jobsFor } from './productions.js'

// Mirrors render.go EnqueueRender and productions.go ApproveProduction: the buttons only show what the backend accepts.

test('canApprove is true only for draft and review, never for an archived production', () => {
  assert.equal(canApprove({ status: 'draft' }), true)
  assert.equal(canApprove({ status: 'review' }), true)
  for (const status of ['approved', 'rendering', 'rendered', 'failed']) {
    assert.equal(canApprove({ status }), false, status)
  }
  assert.equal(canApprove({ status: 'draft', archived: true }), false)
})

test('canRender allows approved, rendered and failed with no queued or running job', () => {
  for (const status of ['approved', 'rendered', 'failed']) {
    assert.equal(canRender({ status }, []), true, status)
  }
  for (const status of ['draft', 'review', 'rendering']) {
    assert.equal(canRender({ status }, []), false, status)
  }
})

test('canRender is false while a job for the production is queued or running, or when archived', () => {
  assert.equal(canRender({ status: 'approved' }, [{ status: 'queued' }]), false)
  assert.equal(canRender({ status: 'rendered' }, [{ status: 'running' }]), false)
  assert.equal(canRender({ status: 'approved', archived: true }, []), false)
  assert.equal(canRender({ status: 'failed' }, [{ status: 'done' }, { status: 'failed' }]), true)
})

test('jobsFor keeps only the jobs of one production, in the order given', () => {
  const renders = [
    { id: 9, production_id: 2, status: 'done' },
    { id: 8, production_id: 1, status: 'failed' },
    { id: 7, production_id: 2, status: 'queued' }
  ]
  assert.deepEqual(jobsFor(renders, 2).map((j) => j.id), [9, 7])
  assert.deepEqual(jobsFor(renders, 3), [])
})

test('isActive and hasActiveJob are true only for queued or running jobs', () => {
  assert.equal(isActive({ status: 'queued' }), true)
  assert.equal(isActive({ status: 'running' }), true)
  assert.equal(isActive({ status: 'done' }), false)
  assert.equal(isActive({ status: 'failed' }), false)
  assert.equal(hasActiveJob([]), false)
  assert.equal(hasActiveJob([{ status: 'done' }, { status: 'running' }]), true)
  assert.equal(hasActiveJob([{ status: 'done' }, { status: 'failed' }]), false)
})

test('canWatch is true only for a rendered production', () => {
  assert.equal(canWatch({ status: 'rendered' }), true)
  for (const status of ['draft', 'approved', 'rendering', 'failed']) {
    assert.equal(canWatch({ status }), false, status)
  }
})
