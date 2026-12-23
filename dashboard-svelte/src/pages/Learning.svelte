<script>
  import { _ } from 'svelte-i18n'
  import RichEditor from '../lib/RichEditor.svelte'
  import Contents from '../lib/Contents.svelte'

  let { source, search = '' } = $props()

  const PAGE_SIZE = 9
  const MIN_LOADING_MS = 500
  const pause = (ms) => new Promise((r) => setTimeout(r, ms))

  let items = $state([])
  let total = $state(0)
  let page = $state(0)
  let pages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)))
  let archived = $state(false)
  let loading = $state(true)
  let busy = $state(false)
  let busyKey = $state('')
  let msg = $state('')
  let err = $state('')

  // modal state: null = closed, otherwise the learning being edited (id null = new)
  let editing = $state(null)
  let dialog
  let viewer
  let contentsEl = $state({})
  let viewing = $state(null)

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
      const p = new URLSearchParams({ source, q: search, archived: archived ? '1' : '', limit: PAGE_SIZE, offset: page * PAGE_SIZE })
      const [r] = await Promise.all([call(`/learnings?${p}`), pause(MIN_LOADING_MS)])
      total = r.total
      if (page > 0 && r.learnings.length === 0) { page = Math.max(0, pages - 1); return load() }
      items = r.learnings
    } catch (e) { err = e.message } finally { loading = false }
  }

  let t, prevKey = ''
  $effect(() => {
    const key = source + '|' + search + '|' + archived
    if (key !== prevKey) { prevKey = key; page = 0 }
    page
    clearTimeout(t)
    t = setTimeout(load, 250)
  })
  const go = (n) => (page = Math.min(Math.max(0, n), pages - 1))

  async function run(fn, ok, key) {
    busy = true; busyKey = key; err = ''; msg = ''
    try { await Promise.all([fn(), pause(MIN_LOADING_MS)]); msg = ok; await load(); return true }
    catch (e) { err = e.message; return false }
    finally { busy = false; busyKey = '' }
  }

  function openEditor(item) {
    editing = item ? { id: item.id, title: item.title, summary: item.summary, description: item.description, storyboard: item.storyboard_asset_id ?? '' } : { id: null, title: '', summary: '', description: '', storyboard: '' }
    err = ''
    dialog.showModal()
  }
  function closeEditor() { dialog.close(); editing = null }

  async function save() {
    const e = editing
    const ok = await run(
      () => e.id
        ? call(`/learnings/${e.id}`, json('PATCH', { title: e.title, summary: e.summary, description: e.description, storyboard_asset_id: Number(e.storyboard) || 0 }))
        : call('/learnings', json('POST', { source, title: e.title, summary: e.summary, description: e.description })),
      $_('learning.saved'), 'save')
    if (ok) closeEditor()
  }

  // DELETE archives (soft delete): nothing is lost, so no confirmation is needed.
  const archive = (it) => run(() => call(`/learnings/${it.id}`, { method: 'DELETE' }), $_('learning.archived_msg'), `archive-${it.id}`)
  const restore = (it) => run(() => call(`/learnings/${it.id}`, json('PATCH', { archived: false })), $_('learning.restored'), `restore-${it.id}`)

  function openStoryboard(it) { viewing = it; viewer.showModal() }

  const fmt = (iso) => new Date(iso).toLocaleDateString()
</script>

{#snippet spin(key)}{#if busyKey === key}<span class="loading loading-spinner loading-xs"></span>{/if}{/snippet}

{#if loading || busy}
  <progress class="progress progress-primary fixed left-0 right-0 top-0 z-50 h-1 w-full rounded-none"></progress>
{/if}

<div class="mb-5 flex items-center justify-between gap-3">
  <div>
    <h1 class="text-xl font-semibold">{$_('learning.title_' + source)}</h1>
    <div class="text-sm text-secondary">{$_('learning.sub_' + source)}</div>
  </div>
  <div class="flex items-center gap-3">
    <label class="flex cursor-pointer items-center gap-2 text-sm">
      <input type="checkbox" class="toggle toggle-sm" bind:checked={archived} />
      {$_('learning.show_archived')}
    </label>
    <span class="badge badge-lg">{total}</span>
    <button class="btn btn-primary btn-sm" onclick={() => openEditor(null)}>+ {$_('learning.add')}</button>
  </div>
</div>

{#if msg}<div class="alert alert-success alert-soft mb-3 py-2 text-sm">{msg}</div>{/if}
{#if err && !editing}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

<div class="grid grid-cols-1 items-stretch gap-4 transition-opacity md:grid-cols-2 xl:grid-cols-3" class:opacity-50={loading && items.length > 0}>
  {#if loading && items.length === 0}
    {#each [1, 2] as n (n)}
      <div class="card border border-base-300 bg-base-100 shadow-sm"><div class="card-body gap-3 p-4">
        <div class="skeleton h-5 w-1/2"></div><div class="skeleton h-4 w-full"></div><div class="skeleton h-4 w-5/6"></div><div class="skeleton h-4 w-2/3"></div>
      </div></div>
    {/each}
  {/if}
  {#each items as it (it.id)}
    <div class="card h-full border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body gap-2 p-4">
        <div class="flex items-start justify-between gap-2">
          <h2 class="text-base font-semibold">{it.title}</h2>
          <span class="shrink-0 text-xs text-secondary">{fmt(it.created_at)}</span>
        </div>
        <p class="h-28 flex-1 overflow-y-auto whitespace-pre-line pr-1 text-sm">{it.summary || '—'}</p>
        <div class="card-actions mt-1 justify-end gap-1">
          {#if it.archived}
            <button class="btn btn-sm" disabled={busy} onclick={() => restore(it)}>{@render spin(`restore-${it.id}`)}{$_('learning.restore')}</button>
          {:else}
            {#if source === 'content_type'}
              <Contents bind:this={contentsEl[it.id]} typeId={it.id} typeTitle={it.title} onchange={load} />
              <button class="btn btn-sm btn-accent btn-soft" onclick={() => contentsEl[it.id].open()}>{$_('contents.title')} ({it.content_count})</button>
            {/if}
            {#if it.storyboard_asset_id}
              <button class="btn btn-sm btn-accent btn-soft" onclick={() => openStoryboard(it)}>{$_('learning.storyboard')}</button>
            {/if}
            <button class="btn btn-sm" disabled={busy} onclick={() => openEditor(it)}>{$_('learning.edit')}</button>
            <button class="btn btn-sm btn-soft" disabled={busy} onclick={() => archive(it)}>{@render spin(`archive-${it.id}`)}{$_('learning.archive')}</button>
          {/if}
        </div>
      </div>
    </div>
  {:else}
    {#if !loading}<div class="col-span-full text-secondary">{$_('learning.empty')}</div>{/if}
  {/each}
</div>

{#if total > PAGE_SIZE}
  <div class="mt-6 flex justify-center">
    <div class="join">
      <button class="btn btn-sm join-item" disabled={page === 0} onclick={() => go(page - 1)}>‹ {$_('library.prev')}</button>
      <button class="btn btn-sm join-item pointer-events-none">{$_('library.page_of', { values: { page: page + 1, pages, total } })}</button>
      <button class="btn btn-sm join-item" disabled={page >= pages - 1} onclick={() => go(page + 1)}>{$_('library.next')} ›</button>
    </div>
  </div>
{/if}

<dialog bind:this={dialog} class="modal" onclose={() => (editing = null)}>
  <div class="modal-box w-11/12 max-w-3xl">
    {#if editing}
      <h3 class="mb-4 text-lg font-semibold">{editing.id ? $_('learning.edit') : $_('learning.add')}</h3>
      <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="l-title">{$_('learning.title_field')}</label>
      <input id="l-title" class="input input-sm mb-3 mt-1 w-full" bind:value={editing.title} placeholder={$_('learning.title_field')} />
      <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="l-sum">{$_('learning.summary_field')}</label>
      <textarea id="l-sum" class="textarea textarea-sm mb-3 mt-1 w-full" rows="2" maxlength="1000" bind:value={editing.summary} placeholder={$_('learning.summary_ph')}></textarea>
      <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">{$_('learning.desc_field')}</div>
      <RichEditor bind:value={editing.description} placeholder={$_('learning.desc_ph')} />
      {#if editing.id}
        <label class="mt-3 block text-xs font-semibold uppercase tracking-wide text-secondary" for="l-sb">{$_('learning.storyboard_field')}</label>
        <input id="l-sb" type="number" min="0" class="input input-sm mt-1 w-full" bind:value={editing.storyboard} placeholder={$_('learning.storyboard_ph')} />
      {/if}
      {#if err}<div class="alert alert-error alert-soft mt-3 py-2 text-sm">{err}</div>{/if}
      <div class="modal-action">
        <button class="btn btn-sm" disabled={busy} onclick={closeEditor}>{$_('learning.cancel')}</button>
        <button class="btn btn-primary btn-sm" disabled={busy || !editing.title.trim()} onclick={save}>{@render spin('save')}{$_('learning.save')}</button>
      </div>
    {/if}
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>

<dialog bind:this={viewer} class="modal" onclose={() => (viewing = null)}>
  <div class="modal-box w-11/12 max-w-6xl">
    {#if viewing}
      <h3 class="mb-3 text-lg font-semibold">{$_('learning.storyboard')}: {viewing.title}</h3>
      <img class="mx-auto max-h-[75vh] w-auto rounded" src={`/library/${viewing.storyboard_asset_id}/file`} alt={viewing.title} />
    {/if}
    <div class="modal-action"><form method="dialog"><button class="btn btn-sm">{$_('learning.close')}</button></form></div>
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>
