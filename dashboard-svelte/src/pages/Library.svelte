<script>
  import { _ } from 'svelte-i18n'

  let { search = '' } = $props()

  const PAGE_SIZE = 9
  let items = $state([])
  let total = $state(0)
  let page = $state(0)
  let pages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)))
  let status = $state('')
  let kind = $state('')
  let archived = $state(false)
  const KINDS = ['', 'video', 'image', 'audio']
  let url = $state('')
  let allowLow = $state(false)
  let title = $state('')
  let files = $state(null)
  let busy = $state(false)
  let busyKey = $state('')
  let loading = $state(true)
  let msg = $state('')
  let err = $state('')

  // Local API answers in a few ms; keep the loading state visible long enough to be felt.
  const MIN_LOADING_MS = 500
  const pause = (ms) => new Promise((r) => setTimeout(r, ms))

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }

  async function load() {
    loading = true
    try {
      const p = new URLSearchParams({ q: search, status, kind, archived: archived ? '1' : '', limit: PAGE_SIZE, offset: page * PAGE_SIZE })
      const [r] = await Promise.all([call(`/library?${p}`), pause(MIN_LOADING_MS)])
      total = r.total
      if (page > 0 && r.assets.length === 0) { page = Math.max(0, pages - 1); return load() }
      items = r.assets.map(v => ({ ...v, tagText: v.tags.join(', ') }))
    } catch (e) { err = e.message } finally { loading = false }
  }

  // Re-query when the topbar search, status filter or page changes (debounced); a new search goes back to page 1.
  let t, prevKey = ''
  $effect(() => {
    const key = search + '|' + status + '|' + kind + '|' + archived
    if (key !== prevKey) { prevKey = key; page = 0 }
    page
    clearTimeout(t)
    t = setTimeout(load, 250)
  })
  const go = (n) => (page = Math.min(Math.max(0, n), pages - 1))

  async function run(fn, ok, key = '') {
    busy = true; busyKey = key; err = ''; msg = ''
    try { await Promise.all([fn(), pause(MIN_LOADING_MS)]); msg = ok; await load() } catch (e) { err = e.message } finally { busy = false; busyKey = '' }
  }

  const addUrl = () => run(async () => {
    await call('/library/import', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ url, title, kind, allow_low_res: allowLow }) })
    url = ''; title = ''
  }, $_('library.added'), 'url')

  const upload = () => run(async () => {
    for (const f of files) {
      const fd = new FormData(); fd.append('file', f); fd.append('title', title)
      await call('/library/upload', { method: 'POST', body: fd })
    }
    files = null; title = ''
  }, $_('library.uploaded'), 'upload')

  const save = (v, extra = {}) => run(() => call(`/library/${v.id}`, {
    method: 'PATCH', headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ title: v.title, description: v.description, tags: v.tagText.split(','), ...extra })
  }), $_('library.saved'), `${extra.status || 'save'}-${v.id}`)

  // DELETE archives (soft delete): row and file are kept, so no confirmation is needed.
  const archive = (v) => run(() => call(`/library/${v.id}`, { method: 'DELETE' }), $_('library.archived_msg'), `archive-${v.id}`)
  const restore = (v) => run(() => call(`/library/${v.id}`, {
    method: 'PATCH', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ archived: false })
  }), $_('library.restored'), `restore-${v.id}`)

</script>

{#snippet spin(key)}{#if busyKey === key}<span class="loading loading-spinner loading-xs"></span>{/if}{/snippet}

{#if loading || busy}
  <progress class="progress progress-primary fixed left-0 right-0 top-0 z-50 h-1 w-full rounded-none"></progress>
{/if}

<div class="mb-5 flex items-center justify-between">
  <div>
    <h1 class="text-xl font-semibold">{$_('library.title')}</h1>
    <div class="text-sm text-secondary">{$_('library.sub')}</div>
  </div>
  <span class="badge badge-lg">{total}</span>
</div>

<div class="card mb-4 border border-base-300 bg-base-100 shadow-sm">
  <div class="card-body gap-3 p-4">
    <div class="flex flex-wrap gap-2">
      <input class="input input-sm min-w-60 flex-1" placeholder={$_('library.url_ph')} bind:value={url} />
      <button class="btn btn-primary btn-sm" disabled={busy || !url} onclick={addUrl}>
        {@render spin('url')}
        {busyKey === 'url' ? $_('library.adding') : $_('library.add_url')}
      </button>
      <label class="label cursor-pointer gap-2 text-xs"><input type="checkbox" class="checkbox checkbox-xs" bind:checked={allowLow} />{$_('library.allow_low')}</label>
    </div>
    <div class="flex flex-wrap gap-2">
      <input class="file-input file-input-sm" type="file" accept="video/*,audio/*,image/*" multiple onchange={(e) => (files = [...e.target.files])} />
      <input class="input input-sm min-w-40 flex-1" placeholder={$_('library.title_ph')} bind:value={title} />
      <button class="btn btn-sm" disabled={busy || !files?.length} onclick={upload}>{@render spin('upload')}{$_('library.upload')}</button>
    </div>
  </div>
</div>

<div class="mb-4 flex flex-wrap items-center gap-3">
  <div role="tablist" class="tabs tabs-box">
    {#each KINDS as k}
      <button role="tab" class="tab" class:tab-active={kind === k} onclick={() => (kind = k)}>{$_(`library.kind_${k || 'all'}`)}</button>
    {/each}
  </div>
  <select class="select select-sm w-36" bind:value={status}>
    <option value="">{$_('library.all')}</option>
    <option value="pending">pending</option>
    <option value="approved">approved</option>
  </select>
  <label class="flex cursor-pointer items-center gap-2 text-sm">
    <input type="checkbox" class="toggle toggle-sm" bind:checked={archived} />
    {$_('library.show_archived')}
  </label>
</div>

{#if msg}<div class="alert alert-success alert-soft mb-3 py-2 text-sm">{msg}</div>{/if}
{#if err}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

<div class="grid grid-cols-1 items-stretch gap-4 transition-opacity md:grid-cols-2 xl:grid-cols-3" class:opacity-50={loading && items.length > 0}>
  {#if loading && items.length === 0}
    {#each [1, 2, 3] as n (n)}
      <div class="card border border-base-300 bg-base-100 shadow-sm">
        <div class="skeleton aspect-video w-full rounded-b-none"></div>
        <div class="card-body gap-3 p-4">
          <div class="skeleton h-4 w-1/3"></div><div class="skeleton h-8 w-full"></div>
          <div class="skeleton h-4 w-1/3"></div><div class="skeleton h-16 w-full"></div>
          <div class="skeleton h-8 w-full"></div>
        </div>
      </div>
    {/each}
  {/if}
  {#each items as v (v.id)}
    <div class="card h-full border border-base-300 bg-base-100 shadow-sm">
      <figure class="aspect-video bg-black">
        {#if v.kind === 'image'}
          <img class="size-full object-contain" src={`/library/${v.id}/file`} alt={v.title} loading="lazy" />
        {:else if v.kind === 'audio'}
          <div class="flex size-full flex-col items-center justify-center gap-3 bg-base-200 text-5xl text-secondary">
            ♪<audio class="w-11/12" src={`/library/${v.id}/file`} controls preload="none"></audio>
          </div>
        {:else}
          <video class="size-full object-contain" src={`/library/${v.id}/file`} controls preload="none"><track kind="captions" /></video>
        {/if}
      </figure>
      <div class="card-body flex-1 gap-1 p-4">
        <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for={`t${v.id}`}>{$_('library.title_field')}</label>
        <input id={`t${v.id}`} class="input input-sm w-full" bind:value={v.title} placeholder={$_('library.title_field')} />
        <label class="mt-1 text-xs font-semibold uppercase tracking-wide text-secondary" for={`d${v.id}`}>{$_('library.desc_field')}</label>
        <textarea id={`d${v.id}`} class="textarea textarea-sm w-full" rows="3" bind:value={v.description} placeholder={$_('library.desc_ph')}></textarea>
        <label class="mt-1 text-xs font-semibold uppercase tracking-wide text-secondary" for={`g${v.id}`}>{$_('library.tags_field')}</label>
        <input id={`g${v.id}`} class="input input-sm w-full" bind:value={v.tagText} placeholder={$_('library.tags_ph')} />
        <div class="mt-2 flex flex-wrap items-center gap-1.5">
          <span class="badge badge-sm badge-primary badge-soft">{$_(`library.kind_${v.kind}`)}</span>
          <span class="badge badge-sm" class:badge-success={v.status === 'approved'} class:badge-warning={v.status === 'pending'}>{v.status}</span>
          <span class="truncate text-xs text-secondary">#{v.id}{v.duration_sec != null ? ` · ${v.duration_sec} ${$_('library.sec')}` : ''}{v.url ? ' · ' + v.url : ''}</span>
        </div>
        <div class="card-actions mt-auto justify-end gap-1 pt-2">
          <button class="btn btn-sm" disabled={busy} onclick={() => save(v)}>{@render spin(`save-${v.id}`)}{$_('library.save')}</button>
          {#if v.status === 'pending'}
            <button class="btn btn-primary btn-sm" disabled={busy} onclick={() => save(v, { status: 'approved' })}>{@render spin(`approved-${v.id}`)}{$_('library.approve')}</button>
          {:else}
            <button class="btn btn-sm btn-outline" disabled={busy} onclick={() => save(v, { status: 'pending' })}>{@render spin(`pending-${v.id}`)}{$_('library.unapprove')}</button>
          {/if}
          {#if v.archived}
            <button class="btn btn-sm" disabled={busy} onclick={() => restore(v)}>{@render spin(`restore-${v.id}`)}{$_('library.restore')}</button>
          {:else}
            <button class="btn btn-sm btn-soft" disabled={busy} onclick={() => archive(v)}>{@render spin(`archive-${v.id}`)}{$_('library.archive')}</button>
          {/if}
        </div>
      </div>
    </div>
  {:else}
    {#if !loading}<div class="col-span-full text-secondary">{$_('library.empty')}</div>{/if}
  {/each}
</div>

{#if total > PAGE_SIZE}
  <div class="mt-6 flex items-center justify-center gap-4">
    <div class="join">
      <button class="btn btn-sm join-item" disabled={page === 0} onclick={() => go(page - 1)}>‹ {$_('library.prev')}</button>
      <button class="btn btn-sm join-item pointer-events-none">{$_('library.page_of', { values: { page: page + 1, pages, total } })}</button>
      <button class="btn btn-sm join-item" disabled={page >= pages - 1} onclick={() => go(page + 1)}>{$_('library.next')} ›</button>
    </div>
  </div>
{/if}
