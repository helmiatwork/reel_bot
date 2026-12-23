<script>
  import { onDestroy, onMount } from 'svelte'
  import { _, locale } from 'svelte-i18n'
  import { hasActiveJob } from '../lib/productions.js'
  import { activeProductionIds, canCancel, canPreview, canRetry, canTop, durationLabel, groupRenders, kindLabel, mergeJobs } from '../lib/renderQueue.js'

  let { onOpenProduction = () => {} } = $props()

  const POLL_MS = 3000
  const TONE = { queued: '', running: 'badge-info', done: 'badge-success', failed: 'badge-error', cancelled: 'badge-warning' }
  const FILTERS = ['all', 'done', 'failed', 'cancelled']
  const fmt = (s) => (s ? new Date(s).toLocaleString($locale) : '')

  let queued = $state([]) // status=queued, in run order
  let running = $state([])
  let recent = $state([]) // newest first, every status
  let prods = $state({}) // production id -> row; detail rows (with parts_done) for active productions
  let historyStatus = $state('all')
  let loading = $state(true)
  let err = $state('')
  let pending = $state({}) // job id -> true while its request is in flight
  let previewId = $state(null)
  let alive = true
  onDestroy(() => { alive = false })

  // Queued jobs come first so they keep their run order; the dedupe drops their repeat in recent.
  const all = $derived(mergeJobs(queued, running, recent))
  const groups = $derived(groupRenders(all, historyStatus))

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }

  async function load() {
    try {
      const [q, r, rec, list] = await Promise.all([
        call('/renders?status=queued&limit=200'),
        call('/renders?status=running&limit=200'),
        call('/renders?limit=200'),
        call('/productions?limit=200')
      ])
      const ids = activeProductionIds(mergeJobs(q.renders, r.renders))
      const details = await Promise.all(ids.map((id) => call(`/productions/${id}`)))
      if (!alive) return
      queued = q.renders; running = r.renders; recent = rec.renders
      const next = Object.fromEntries(list.productions.map((p) => [p.id, p]))
      for (const d of details) next[d.id] = d
      prods = next
      err = ''
    } catch (e) { if (alive) err = e.message } finally { loading = false }
  }

  // Poll only while a job is queued or running; the effect's cleanup stops it when the page is left.
  $effect(() => {
    if (!hasActiveJob(all)) return
    const timer = setInterval(load, POLL_MS)
    return () => clearInterval(timer)
  })

  onMount(load)

  async function act(job, path) {
    if (pending[job.id]) return
    pending = { ...pending, [job.id]: true }
    err = ''
    try { await call(path, { method: 'POST' }); await load() } catch (e) { err = e.message } finally {
      const next = { ...pending }
      delete next[job.id]
      pending = next
    }
  }

  const cancel = (j) => confirm($_('render_queue.cancel_confirm')) && act(j, `/renders/${j.id}/cancel`)
  const kind = (j) => { const l = kindLabel(j, prods[j.production_id]?.part_count); return $_(l.key, { values: l.values }) }
  const togglePreview = (j) => { previewId = previewId === j.id ? null : j.id }
</script>

{#if loading || Object.keys(pending).length}
  <progress class="progress progress-primary fixed left-0 right-0 top-0 z-50 h-1 w-full rounded-none"></progress>
{/if}

<div class="mb-5 flex items-center justify-between gap-3">
  <div>
    <h1 class="text-xl font-semibold">{$_('render_queue.title')}</h1>
    <div class="text-sm text-secondary">{$_('render_queue.sub')}</div>
  </div>
</div>
{#if err}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

{#snippet jobRow(j)}
  {@const prod = prods[j.production_id]}
  <tr class="align-top">
    <td>
      <button class="link link-hover break-words text-left font-semibold" onclick={() => onOpenProduction(j.production_id)} title={$_('render_queue.open')}>{j.title}</button>
      {#if prod?.parts_done !== undefined && prod.part_count}
        <div class="text-xs text-secondary">{$_('render_queue.progress', { values: { done: prod.parts_done, total: prod.part_count } })}</div>
      {/if}
    </td>
    <td class="text-sm">{kind(j)}</td>
    <td>
      <div class="flex flex-wrap items-center gap-1">
        <span class="badge badge-sm {TONE[j.status]}">{$_('render_queue.st_' + j.status)}</span>
        {#if j.cancel_requested}<span class="badge badge-sm badge-warning">{$_('render_queue.cancelling')}</span>{/if}
      </div>
      {#if j.position}<div class="mt-1 text-xs text-secondary">{$_('render_queue.position', { values: { position: j.position } })}</div>{/if}
    </td>
    <td class="text-sm text-secondary">{durationLabel(j.duration_seconds)}</td>
    <td class="max-w-xs text-sm">
      {#if j.error}
        <details>
          <summary class="cursor-pointer text-xs">{$_('render_queue.show_error')}</summary>
          <pre class="mt-1 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded bg-base-200 p-2 text-xs">{j.error}</pre>
        </details>
      {/if}
    </td>
    <td>
      <div class="flex flex-wrap gap-1">
        {#if canCancel(j)}<button class="btn btn-xs" disabled={!!pending[j.id]} onclick={() => cancel(j)}>{$_('render_queue.cancel')}</button>{/if}
        {#if canTop(j)}<button class="btn btn-xs" disabled={!!pending[j.id]} onclick={() => act(j, `/renders/${j.id}/top`)}>{$_('render_queue.top')}</button>{/if}
        {#if canRetry(j)}<button class="btn btn-xs" disabled={!!pending[j.id]} onclick={() => act(j, `/renders/${j.id}/retry`)}>{$_('render_queue.retry')}</button>{/if}
        {#if canPreview(j, all)}<button class="btn btn-xs" onclick={() => togglePreview(j)}>{previewId === j.id ? $_('render_queue.hide_preview') : $_('render_queue.preview')}</button>{/if}
      </div>
    </td>
  </tr>
  {#if previewId === j.id}
    <tr>
      <td colspan="6">
        <!-- svelte-ignore a11y_media_has_caption: renders have no caption file -->
        <video class="w-full max-w-xl rounded border border-base-300 bg-black" controls preload="metadata" src={`/renders/${j.id}/video`}></video>
      </td>
    </tr>
  {/if}
{/snippet}

{#snippet table(rows, empty)}
  <div class="mb-6 overflow-x-auto rounded-box border border-base-300 bg-base-100">
    <table class="table">
      <thead>
        <tr>
          <th>{$_('render_queue.col_production')}</th>
          <th>{$_('render_queue.col_kind')}</th>
          <th>{$_('render_queue.col_status')}</th>
          <th>{$_('render_queue.col_duration')}</th>
          <th>{$_('render_queue.col_error')}</th>
          <th>{$_('render_queue.col_actions')}</th>
        </tr>
      </thead>
      <tbody>
        {#each rows as j (j.id)}
          {@render jobRow(j)}
        {:else}
          <tr><td colspan="6" class="text-secondary">{empty}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
{/snippet}

<h2 class="mb-2 text-sm font-semibold">{$_('render_queue.running')}</h2>
{@render table(groups.running, $_('render_queue.empty_running'))}

<h2 class="mb-2 text-sm font-semibold">{$_('render_queue.waiting')}</h2>
{@render table(groups.queued, $_('render_queue.empty_queue'))}

<div class="mb-2 flex items-center justify-between gap-3">
  <h2 class="text-sm font-semibold">{$_('render_queue.history')}</h2>
  <select class="select select-sm w-40" bind:value={historyStatus} aria-label={$_('render_queue.history')}>
    {#each FILTERS as s (s)}
      <option value={s}>{s === 'all' ? $_('render_queue.all') : $_('render_queue.st_' + s)}</option>
    {/each}
  </select>
</div>
{@render table(groups.history, $_('render_queue.empty_history'))}
