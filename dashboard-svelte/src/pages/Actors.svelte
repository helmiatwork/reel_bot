<script>
  import { _ } from 'svelte-i18n'

  let { search = '' } = $props()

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

  // modal state: null = closed, otherwise the actor being edited (id null = new); media = [{id, kind, title}]
  let editing = $state(null)
  let dialog
  let picking = $state(false)
  let pool = $state([])
  let upFiles = $state(null)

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
      const p = new URLSearchParams({ q: search, archived: archived ? '1' : '', limit: PAGE_SIZE, offset: page * PAGE_SIZE })
      const [r] = await Promise.all([call(`/actors?${p}`), pause(MIN_LOADING_MS)])
      total = r.total
      if (page > 0 && r.actors.length === 0) { page = Math.max(0, pages - 1); return load() }
      items = r.actors
    } catch (e) { err = e.message } finally { loading = false }
  }

  let t, prevKey = ''
  $effect(() => {
    const key = search + '|' + archived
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
    editing = item
      ? { id: item.id, name: item.name, description: item.description, tagText: item.tags.join(', '), media: [...item.media] }
      : { id: null, name: '', description: '', tagText: '', media: [] }
    err = ''; picking = false; upFiles = null
    dialog.showModal()
  }
  function closeEditor() { dialog.close(); editing = null }

  const removeMedia = (id) => (editing.media = editing.media.filter((m) => m.id !== id))

  async function upload() {
    busy = true; busyKey = 'upload'; err = ''
    try {
      for (const f of upFiles) {
        const fd = new FormData(); fd.append('file', f)
        const a = await call('/library/upload', { method: 'POST', body: fd })
        if (a.kind === 'audio') throw new Error($_('actors.no_audio'))
        if (!editing.media.some((m) => m.id === a.id)) editing.media.push({ id: a.id, kind: a.kind, title: a.title })
      }
      upFiles = null
    } catch (e) { err = e.message } finally { busy = false; busyKey = '' }
  }

  async function openPicker() {
    picking = !picking
    if (!picking) return
    try {
      const [i, v] = await Promise.all([call('/library?kind=image&limit=48'), call('/library?kind=video&limit=48')])
      pool = [...i.assets, ...v.assets]
    } catch (e) { err = e.message }
  }
  const picked = (id) => editing.media.some((m) => m.id === id)
  const togglePick = (a) => (picked(a.id) ? removeMedia(a.id) : editing.media.push({ id: a.id, kind: a.kind, title: a.title }))

  async function save() {
    const e = editing
    const body = { name: e.name, description: e.description, tags: e.tagText.split(','), media: e.media.map((m) => m.id) }
    const ok = await run(
      () => (e.id ? call(`/actors/${e.id}`, json('PATCH', body)) : call('/actors', json('POST', body))),
      $_('actors.saved'), 'save')
    if (ok) closeEditor()
  }

  // DELETE archives (soft delete): nothing is lost, so no confirmation is needed.
  const archive = (it) => run(() => call(`/actors/${it.id}`, { method: 'DELETE' }), $_('actors.archived_msg'), `archive-${it.id}`)
  const restore = (it) => run(() => call(`/actors/${it.id}`, json('PATCH', { archived: false })), $_('actors.restored'), `restore-${it.id}`)
</script>

{#snippet spin(key)}{#if busyKey === key}<span class="loading loading-spinner loading-xs"></span>{/if}{/snippet}

{#snippet thumb(m, cls)}
  {#if m.kind === 'image'}
    <img class={cls} src={`/library/${m.id}/file`} alt={m.title} loading="lazy" />
  {:else}
    <video class={cls} src={`/library/${m.id}/file#t=0.1`} muted preload="metadata"><track kind="captions" /></video>
  {/if}
{/snippet}

{#if loading || busy}
  <progress class="progress progress-primary fixed left-0 right-0 top-0 z-50 h-1 w-full rounded-none"></progress>
{/if}

<div class="mb-5 flex items-center justify-between gap-3">
  <div>
    <h1 class="text-xl font-semibold">{$_('actors.title')}</h1>
    <div class="text-sm text-secondary">{$_('actors.sub')}</div>
  </div>
  <div class="flex items-center gap-3">
    <label class="flex cursor-pointer items-center gap-2 text-sm">
      <input type="checkbox" class="toggle toggle-sm" bind:checked={archived} />
      {$_('actors.show_archived')}
    </label>
    <span class="badge badge-lg">{total}</span>
    <button class="btn btn-primary btn-sm" onclick={() => openEditor(null)}>+ {$_('actors.add')}</button>
  </div>
</div>

{#if msg}<div class="alert alert-success alert-soft mb-3 py-2 text-sm">{msg}</div>{/if}
{#if err && !editing}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

<div class="grid grid-cols-1 items-stretch gap-4 transition-opacity md:grid-cols-2 xl:grid-cols-3" class:opacity-50={loading && items.length > 0}>
  {#if loading && items.length === 0}
    {#each [1, 2, 3] as n (n)}
      <div class="card border border-base-300 bg-base-100 shadow-sm"><div class="skeleton aspect-video rounded-b-none"></div><div class="card-body gap-3 p-4"><div class="skeleton h-5 w-1/2"></div><div class="skeleton h-4 w-full"></div></div></div>
    {/each}
  {/if}
  {#each items as it (it.id)}
    <div class="card h-full border border-base-300 bg-base-100 shadow-sm">
      <figure class="aspect-video w-full bg-base-200">
        {#if it.media.length}
          {@render thumb(it.media[0], 'size-full object-cover')}
        {:else}
          <span class="text-4xl text-secondary">☺</span>
        {/if}
      </figure>
      <div class="card-body gap-2 p-4">
        <div class="flex items-start justify-between gap-2">
          <h2 class="text-base font-semibold">{it.name}</h2>
          <span class="badge badge-sm shrink-0">{it.media.length} {$_('actors.media')}</span>
        </div>
        {#if it.media.length > 1}
          <div class="flex gap-1 overflow-x-auto">
            {#each it.media.slice(1, 7) as m (m.id)}<div class="size-10 shrink-0 overflow-hidden rounded bg-base-200">{@render thumb(m, 'size-full object-cover')}</div>{/each}
          </div>
        {/if}
        {#if it.tags.length}<div class="flex flex-wrap gap-1">{#each it.tags as tg (tg)}<span class="badge badge-sm badge-soft badge-primary">{tg}</span>{/each}</div>{/if}
        <p class="h-16 flex-1 overflow-y-auto whitespace-pre-line pr-1 text-sm">{it.description || '—'}</p>
        <div class="card-actions mt-1 justify-end gap-1">
          {#if it.archived}
            <button class="btn btn-sm" disabled={busy} onclick={() => restore(it)}>{@render spin(`restore-${it.id}`)}{$_('actors.restore')}</button>
          {:else}
            <button class="btn btn-sm" disabled={busy} onclick={() => openEditor(it)}>{$_('actors.edit')}</button>
            <button class="btn btn-sm btn-soft" disabled={busy} onclick={() => archive(it)}>{@render spin(`archive-${it.id}`)}{$_('actors.archive')}</button>
          {/if}
        </div>
      </div>
    </div>
  {:else}
    {#if !loading}<div class="col-span-full text-secondary">{$_('actors.empty')}</div>{/if}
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
      <h3 class="mb-4 text-lg font-semibold">{editing.id ? $_('actors.edit') : $_('actors.add')}</h3>
      <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="a-name">{$_('actors.name_field')}</label>
      <input id="a-name" class="input input-sm mb-3 mt-1 w-full" bind:value={editing.name} placeholder={$_('actors.name_field')} />
      <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="a-tags">{$_('actors.tags_field')}</label>
      <input id="a-tags" class="input input-sm mb-3 mt-1 w-full" bind:value={editing.tagText} placeholder={$_('actors.tags_ph')} />
      <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="a-desc">{$_('actors.desc_field')}</label>
      <textarea id="a-desc" class="textarea textarea-sm mb-3 mt-1 w-full" rows="3" maxlength="1000" bind:value={editing.description} placeholder={$_('actors.desc_ph')}></textarea>

      <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">{$_('actors.media_field')}</div>
      <div class="mb-2 grid grid-cols-3 gap-2 sm:grid-cols-4">
        {#each editing.media as m (m.id)}
          <div class="relative aspect-square overflow-hidden rounded border border-base-300 bg-base-200">
            {@render thumb(m, 'size-full object-cover')}
            <button class="btn btn-circle btn-xs absolute right-1 top-1" aria-label={$_('actors.remove')} onclick={() => removeMedia(m.id)}>✕</button>
          </div>
        {:else}
          <div class="col-span-full text-sm text-secondary">{$_('actors.no_media')}</div>
        {/each}
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <input class="file-input file-input-sm" type="file" accept="video/*,image/*" multiple onchange={(e) => (upFiles = [...e.target.files])} />
        <button class="btn btn-sm" disabled={busy || !upFiles?.length} onclick={upload}>{@render spin('upload')}{$_('actors.upload')}</button>
        <button class="btn btn-sm btn-soft" onclick={openPicker}>{$_('actors.pick')}</button>
      </div>
      {#if picking}
        <div class="mt-3 grid max-h-60 grid-cols-4 gap-2 overflow-y-auto sm:grid-cols-6">
          {#each pool as a (a.id)}
            <button class="relative aspect-square overflow-hidden rounded border-2 bg-base-200" class:border-primary={picked(a.id)} class:border-transparent={!picked(a.id)} title={a.title} onclick={() => togglePick(a)}>
              {@render thumb(a, 'size-full object-cover')}
            </button>
          {:else}
            <div class="col-span-full text-sm text-secondary">{$_('actors.pool_empty')}</div>
          {/each}
        </div>
      {/if}

      {#if err}<div class="alert alert-error alert-soft mt-3 py-2 text-sm">{err}</div>{/if}
      <div class="modal-action">
        <button class="btn btn-sm" disabled={busy} onclick={closeEditor}>{$_('actors.cancel')}</button>
        <button class="btn btn-primary btn-sm" disabled={busy || !editing.name.trim()} onclick={save}>{@render spin('save')}{$_('actors.save')}</button>
      </div>
    {/if}
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>
