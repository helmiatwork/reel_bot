<script>
  import { _, locale } from 'svelte-i18n'
  import { canApprove, canRender, canWatch, hasActiveJob, jobsFor, parsePartCount, selectedParts } from '../lib/productions.js'
  import { canPreview, collectPages, partRows, sortNewest } from '../lib/renderQueue.js'

  let { search = '', focusId = null } = $props()

  const POLL_MS = 3000
  const TONE = { draft: '', review: 'badge-warning', approved: 'badge-primary', rendering: 'badge-info', rendered: 'badge-success', failed: 'badge-error' }
  const tone = (s) => TONE[s] ?? ''
  const fmt = (s) => (s ? new Date(s).toLocaleString($locale) : '')

  let items = $state([])
  let total = $state(0)
  let loading = $state(true)
  let busy = $state(false)
  let err = $state('')

  let detail = $state(null) // ProductionDetail of the open dialog
  let jobs = $state([]) // render jobs of that production, newest first
  let partInput = $state('') // the part_count field, as typed
  let picked = $state([]) // part numbers ticked for a render
  let previewPart = $state(null) // part whose video is open
  let dlg

  const active = $derived(hasActiveJob(jobs))
  const partCountNew = $derived(parsePartCount(partInput))
  const chosen = $derived(detail ? selectedParts(picked, detail.part_count) : [])
  const videoSrc = $derived(detail ? `/productions/${detail.id}/video?job=${jobs.find((j) => j.status === 'done')?.id ?? 0}` : '')

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }
  const json = (method, body) => ({ method, headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) })

  async function load() {
    loading = true
    try {
      const r = await call(`/productions?${new URLSearchParams({ q: search, limit: 100 })}`)
      items = r.productions; total = r.total
    } catch (e) { err = e.message } finally { loading = false }
  }
  let t
  $effect(() => {
    const q = search // re-run the search on every keystroke, debounced
    clearTimeout(t)
    t = setTimeout(load, 250)
    return () => clearTimeout(t)
  })

  // Every render of this production, read page by page; the client filter keeps the answer right if the server ignores production_id.
  async function fetchProduction(id) {
    const [d, rows] = await Promise.all([
      call(`/productions/${id}`),
      collectPages((offset) => call(`/renders?production_id=${id}&limit=200&offset=${offset}`).then((r) => r.renders))
    ])
    return { d, jobs: sortNewest(jobsFor(rows, id)) }
  }

  // A new part_count (from this dialog or from the server) resets the field and the ticks; the same count keeps what was typed.
  function applyDetail(d, j) {
    if (detail?.id !== d.id || detail.part_count !== d.part_count) { partInput = String(d.part_count); picked = [] }
    if (detail?.id !== d.id) previewPart = null
    detail = d; jobs = j
  }

  async function refresh(id) {
    try {
      const v = await fetchProduction(id)
      if (detail?.id === id) applyDetail(v.d, v.jobs) // the dialog may have closed while this was in flight
    } catch (e) { err = e.message }
  }

  async function open(id) {
    err = ''
    try {
      const v = await fetchProduction(id)
      applyDetail(v.d, v.jobs)
      dlg.showModal()
    } catch (e) { err = e.message }
  }

  // The render queue asks for one production to open here.
  $effect(() => { if (focusId) open(focusId) })

  // Poll only while a job is queued or running; the effect's cleanup stops it on close or page change.
  $effect(() => {
    if (!active || !detail) return
    const id = detail.id
    const timer = setInterval(() => refresh(id), POLL_MS)
    return () => clearInterval(timer)
  })

  async function approve() {
    busy = true; err = ''
    const id = detail.id
    try {
      const v = await call(`/productions/${id}/approve`, json('POST', { updated_at: detail.updated_at }))
      if (detail?.id === id) detail = v // the dialog may now show another production
      await load()
    } catch (e) {
      err = e.message
      await refresh(id) // re-read the current version before the user approves again
    } finally { busy = false }
  }

  // No argument: every part (or the one full.sh render when part_count is 0). An empty list is refused, because the server would render all parts.
  async function render(parts) {
    if (parts && parts.length === 0) return
    busy = true; err = ''
    const id = detail.id
    try {
      await call(`/productions/${id}/render`, parts ? json('POST', { parts }) : { method: 'POST' })
      picked = []
      await refresh(id)
    } catch (e) { err = e.message } finally { busy = false }
  }

  // Changing part_count drops the approval on the server; the dialog then shows draft again.
  async function savePartCount() {
    const n = partCountNew
    if (n === null) { err = $_('productions.part_count_invalid'); return }
    busy = true; err = ''
    const id = detail.id
    try {
      await call(`/productions/${id}`, json('PATCH', { part_count: n }))
      await refresh(id)
      await load()
    } catch (e) { err = e.message } finally { busy = false }
  }

  async function cancelAll() {
    if (!confirm($_('productions.cancel_all_confirm'))) return
    busy = true; err = ''
    const id = detail.id
    try {
      await call(`/productions/${id}/cancel-renders`, { method: 'POST' })
      await refresh(id)
    } catch (e) { err = e.message } finally { busy = false }
  }

  const togglePick = (part) => { picked = picked.includes(part) ? picked.filter((p) => p !== part) : [...picked, part] }
  const togglePreview = (part) => { previewPart = previewPart === part ? null : part }

  function close() {
    detail = null; jobs = []; err = ''; picked = []; previewPart = null
  }
</script>

{#if loading || busy}
  <progress class="progress progress-primary fixed left-0 right-0 top-0 z-50 h-1 w-full rounded-none"></progress>
{/if}

<div class="mb-5 flex items-center justify-between gap-3">
  <div>
    <h1 class="text-xl font-semibold">{$_('productions.title')}</h1>
    <div class="text-sm text-secondary">{$_('productions.sub')}</div>
  </div>
  <span class="badge badge-lg">{total}</span>
</div>
{#if err && !detail}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

<div class="overflow-x-auto rounded-box border border-base-300 bg-base-100">
  <table class="table">
    <thead>
      <tr>
        <th>{$_('productions.title')}</th>
        <th>{$_('productions.status')}</th>
        <th>{$_('productions.part_count')}</th>
        <th>{$_('productions.updated')}</th>
      </tr>
    </thead>
    <tbody>
      {#each items as it (it.id)}
        <tr>
          <td><button class="link link-hover text-left font-semibold" onclick={() => open(it.id)}>{it.title}</button></td>
          <td><span class="badge badge-sm {tone(it.status)}">{$_('productions.st_' + it.status)}</span></td>
          <td class="text-sm">{it.part_count}</td>
          <td class="text-sm text-secondary">{fmt(it.updated_at)}</td>
        </tr>
      {:else}
        {#if !loading}<tr><td colspan="4" class="text-secondary">{$_('productions.empty')}</td></tr>{/if}
      {/each}
    </tbody>
  </table>
</div>

<dialog bind:this={dlg} class="modal" onclose={close}>
  <div class="modal-box w-11/12 max-w-6xl">
    {#if detail}
      <div class="mb-4 flex flex-wrap items-center gap-3">
        <h2 class="min-w-0 flex-1 text-lg font-semibold break-words">{detail.title}</h2>
        <span class="badge {tone(detail.status)}">{$_('productions.st_' + detail.status)}</span>
        <span class="text-sm text-secondary">{$_('productions.updated')}: {fmt(detail.updated_at)}</span>
      </div>

      <div class="mb-4 grid gap-3 text-sm md:grid-cols-3">
        <div class="md:col-span-3"><div class="text-secondary">{$_('productions.idea')}</div><p class="whitespace-pre-line break-words">{detail.idea}</p></div>
        <div><div class="text-secondary">{$_('productions.style')}</div><div>{detail.style?.name ?? $_('productions.no_style')}</div></div>
        <div><div class="text-secondary">{$_('productions.voice')}</div><div>{detail.voice?.name ?? $_('productions.no_voice')}</div></div>
        <div><div class="text-secondary">{$_('productions.project_dir')}</div><div class="font-mono font-semibold break-all">{detail.project_dir ? `${detail.project_dir}/full.sh` : $_('productions.not_set')}</div></div>
        {#if detail.notes}<div class="md:col-span-3"><div class="text-secondary">{$_('productions.notes')}</div><p class="whitespace-pre-line break-words">{detail.notes}</p></div>{/if}
      </div>

      <div class="mb-4">
        <div class="mb-1 text-sm font-semibold">{$_('productions.part_count')}</div>
        <div class="flex flex-wrap items-center gap-2">
          <input class="input input-sm w-24" type="text" inputmode="numeric" aria-label={$_('productions.part_count')} aria-invalid={partCountNew === null} disabled={busy || active} bind:value={partInput} />
          <button class="btn btn-sm" disabled={busy || active || partCountNew === null || partCountNew === detail.part_count} onclick={savePartCount}>{$_('productions.save_parts')}</button>
          {#if detail.part_count > 0}<span class="text-sm text-secondary">{$_('productions.progress', { values: { done: detail.parts_done, total: detail.part_count } })}</span>{/if}
        </div>
        <div class="mt-1 text-xs text-secondary">{$_('productions.part_count_hint')} {$_('productions.part_count_reset')}</div>
        {#if partCountNew === null && partInput !== ''}<div class="mt-1 text-xs text-error">{$_('productions.part_count_invalid')}</div>{/if}
      </div>

      {#if detail.part_count > 0}
        <div class="mb-1 text-sm font-semibold">{$_('productions.parts')}</div>
        <ul class="mb-4 flex flex-col gap-1 text-sm">
          {#each partRows(detail.id, detail.part_count, jobs) as row (row.part)}
            <li class="flex flex-wrap items-center gap-2 rounded border border-base-300 p-2">
              <input type="checkbox" class="checkbox checkbox-sm" aria-label={$_('render_queue.kind_part', { values: { part: row.part } })} checked={picked.includes(row.part)} disabled={busy} onchange={() => togglePick(row.part)} />
              <span class="font-semibold">{$_('render_queue.kind_part', { values: { part: row.part } })}</span>
              {#if row.job}<span class="badge badge-sm">{$_('render_queue.st_' + row.job.status)}</span>{:else}<span class="text-secondary">{$_('productions.part_none')}</span>{/if}
              {#if row.job && canPreview(row.job, jobs)}<button class="btn btn-xs" onclick={() => togglePreview(row.part)}>{previewPart === row.part ? $_('render_queue.hide_preview') : $_('render_queue.preview')}</button>{/if}
              {#if row.job && previewPart === row.part}
                <!-- svelte-ignore a11y_media_has_caption: renders have no caption file -->
                <video class="w-full rounded border border-base-300 bg-black" controls preload="metadata" src={`/renders/${row.job.id}/video`}></video>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}

      {#if canWatch(detail)}
        <!-- svelte-ignore a11y_media_has_caption: no caption file exists for renders; the narration is in the beats table below -->
        <video class="mb-4 w-full rounded border border-base-300 bg-black" controls preload="metadata" src={videoSrc}></video>
      {:else}
        <div class="mb-4 text-sm text-secondary">{$_('productions.no_video')}</div>
      {/if}

      <div class="mb-1 text-sm font-semibold">{$_('productions.beats')} ({detail.beats.length})</div>
      {#if detail.beats.length}
        <div class="mb-5 overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr><th>{$_('productions.col_position')}</th><th>{$_('productions.col_narration')}</th><th>{$_('productions.col_visual')}</th><th>{$_('productions.col_seconds')}</th><th>{$_('productions.col_sfx')}</th></tr>
            </thead>
            <tbody>
              {#each detail.beats as b (b.position)}
                <tr class="align-top">
                  <td>{b.position}</td>
                  <td class="whitespace-pre-line break-words">{b.narration}</td>
                  <td class="whitespace-pre-line break-words">{b.visual}</td>
                  <td>{b.seconds}</td>
                  <td class="break-words">{b.sfx}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <div class="mb-5 text-sm text-secondary">{$_('productions.no_beats')}</div>
      {/if}

      <div class="mb-1 text-sm font-semibold">{$_('productions.renders')}</div>
      {#if jobs.length}
        <ul class="mb-2 flex flex-col gap-2 text-sm">
          {#each jobs as j (j.id)}
            <li class="rounded border border-base-300 p-2">
              <div class="flex items-center gap-2">
                <span class="badge badge-sm">{$_('productions.job_' + j.status)}</span>
                <span class="text-secondary">#{j.id} · {fmt(j.created_at)}</span>
              </div>
              {#if j.error}
                <div class="mt-1 text-xs text-secondary">{$_('productions.job_error')}</div>
                <pre class="mt-1 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded bg-base-200 p-2 text-xs">{j.error}</pre>
              {/if}
            </li>
          {/each}
        </ul>
      {:else}
        <div class="mb-2 text-sm text-secondary">{$_('productions.no_renders')}</div>
      {/if}

      {#if err}<div class="alert alert-error alert-soft mt-3 py-2 text-sm">{err}</div>{/if}
      <div class="modal-action">
        {#if canApprove(detail)}
          <button class="btn btn-primary btn-sm" disabled={busy} onclick={approve}>{busy ? $_('productions.approving') : $_('productions.approve')}</button>
        {/if}
        {#if canRender(detail, jobs)}
          {#if detail.part_count > 0}
            <button class="btn btn-sm" disabled={busy} onclick={() => render()}>{$_('productions.render_all')}</button>
            <button class="btn btn-sm" disabled={busy || chosen.length === 0} onclick={() => render(chosen)}>{$_('productions.render_selected', { values: { n: chosen.length } })}</button>
          {:else}
            <button class="btn btn-sm" disabled={busy} onclick={() => render()}>{$_('productions.render')}</button>
          {/if}
        {/if}
        {#if active}
          <button class="btn btn-sm btn-error btn-outline" disabled={busy} onclick={cancelAll}>{$_('productions.cancel_all')}</button>
        {/if}
        <button class="btn btn-sm" onclick={() => dlg.close()}>{$_('learning.cancel')}</button>
      </div>
    {/if}
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>
