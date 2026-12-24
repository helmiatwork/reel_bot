<script>
  import { onDestroy, onMount } from 'svelte'
  import { _, locale } from 'svelte-i18n'
  import { hasActiveJob } from '../lib/productions.js'
  import { activeProductionIds, canCancel, canPreview, canRetryHere, canTop, collectPages, durationLabel, groupRenders, kindLabel, mergeJobs, sortNewest } from '../lib/renderQueue.js'

  let { onOpenProduction = () => {} } = $props()

  const POLL_MS = 3000
  const PAGE = 200
  const TONE = { queued: '', running: 'badge-info', done: 'badge-success', failed: 'badge-error', cancelled: 'badge-warning' }
  const FILTERS = ['all', 'done', 'failed', 'cancelled']
  const fmt = (s) => (s ? new Date(s).toLocaleString($locale) : '')

  let queued = $state([]) // every queued job, in run order
  let running = $state([]) // every running job
  let history = $state([]) // newest done, failed and cancelled jobs, newest first
  let prods = $state({}) // production id -> row; detail rows (with parts_done) for active productions
  let historyStatus = $state('all')
  let loading = $state(true)
  let loadErr = $state('') // the last load or poll failed
  let actErr = $state('') // the last button action failed
  let pending = $state({}) // job id -> true while its request is in flight
  let previewId = $state(null)
  let alive = true
  let loadsInFlight = 0 // the poll skips its tick while a load is still on the way
  let reqId = 0
  let applied = 0 // a load answer started before the last action is stale and dropped
  onDestroy(() => { alive = false })

  const all = $derived(mergeJobs(queued, running, history))
  const activeIds = $derived(activeProductionIds(all))
  const groups = $derived(groupRenders(all, historyStatus))

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }

  // Queued and running are read in full, page by page; each finished status gives its newest page.
  const byStatus = (status) => collectPages((offset) => call(`/renders?status=${status}&limit=${PAGE}&offset=${offset}`).then((r) => r.renders), PAGE)
  const newestPage = (status) => call(`/renders?status=${status}&limit=${PAGE}`).then((r) => r.renders)

  async function load() {
    const id = ++reqId
    loadsInFlight++
    try {
      const [q, r, h, list] = await Promise.all([
        byStatus('queued'),
        byStatus('running'),
        Promise.all(['done', 'failed', 'cancelled'].map(newestPage)).then((p) => sortNewest(p.flat())),
        call(`/productions?limit=${PAGE}`)
      ])
      const details = await Promise.all(activeProductionIds([...q, ...r]).map((pid) => call(`/productions/${pid}`)))
      if (!alive || id < applied) return
      applied = id
      queued = q; running = r; history = h
      const next = Object.fromEntries(list.productions.map((p) => [p.id, p]))
      for (const d of details) next[d.id] = d
      prods = next
      loadErr = ''
    } catch (e) { if (alive && id >= applied) loadErr = e.message } finally {
      loadsInFlight--
      loading = false
    }
  }

  // Poll only while a job is queued or running; the effect's cleanup stops it when the page is left.
  $effect(() => {
    if (!hasActiveJob(all)) return
    const timer = setInterval(() => { if (!loadsInFlight) load() }, POLL_MS)
    return () => clearInterval(timer)
  })

  onMount(load)

  async function act(job, path) {
    if (pending[job.id]) return
    pending = { ...pending, [job.id]: true }
    actErr = ''
    try {
      await call(path, { method: 'POST' })
    } catch (e) { actErr = e.message } finally {
      applied = ++reqId // every load that started before this action is stale now
      await load()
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
{#if loadErr}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{loadErr}</div>{/if}
{#if actErr}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{actErr}</div>{/if}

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
        {#if canRetryHere(j, activeIds)}<button class="btn btn-xs" disabled={!!pending[j.id]} onclick={() => act(j, `/renders/${j.id}/retry`)}>{$_('render_queue.retry')}</button>{/if}
        {#if canPreview(j, all)}<button class="btn btn-xs" onclick={() => togglePreview(j)}>{previewId === j.id ? $_('render_queue.hide_preview') : $_('render_queue.preview')}</button>{/if}
      </div>
    </td>
  </tr>
  {#if previewId === j.id && canPreview(j, all)}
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
