<script>
  import { _ } from 'svelte-i18n'
  import ContentSheet from '../lib/ContentSheet.svelte'

  let { search = '' } = $props()

  const BEAT_FIELDS = ['purpose', 'caption', 'narration', 'voice', 'scene', 'shot_type', 'camera', 'transition', 'lighting', 'props', 'text_overlay',
    'characters', 'character_positions', 'character_motion', 'background', 'sfx', 'music', 'shot_count', 'source_notes']

  let items = $state([])
  let total = $state(0)
  let loading = $state(true)
  let busy = $state(false)
  let err = $state('')
  let msg = $state('')
  let archived = $state(false)

  let detail = $state(null) // full copy being edited
  let actors = $state([])
  let contents = $state([])
  let pickId = $state('')
  let pickUrl = $state('')
  let dlg, newDlg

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
      const p = new URLSearchParams({ q: search, archived: archived ? '1' : '', limit: 100 })
      const r = await call(`/copies?${p}`)
      items = r.copies; total = r.total
    } catch (e) { err = e.message } finally { loading = false }
  }
  let t, prevKey = ''
  $effect(() => {
    const key = search + '|' + archived
    if (key === prevKey && items.length) return
    prevKey = key
    clearTimeout(t)
    t = setTimeout(load, 250)
  })

  async function open(id) {
    err = ''; msg = ''
    try {
      const [d, a] = await Promise.all([call(`/copies/${id}`), call('/actors?limit=200')])
      actors = a.actors
      detail = {
        ...d,
        roles: d.roles.map((r) => ({ ...r, actor: r.actor_id ?? '' })),
        beats: d.beats.map((b) => ({ ...b, bg: b.new_background ?? '', cnotes: b.copy_notes ?? '' }))
      }
      dlg.showModal()
    } catch (e) { err = e.message }
  }

  async function save() {
    busy = true; err = ''
    const d = detail
    try {
      const r = await call(`/copies/${d.id}`, json('PATCH', {
        title: d.title, status: d.status, notes: d.notes,
        roles: d.roles.map((x) => ({ role: x.role, actor_id: Number(x.actor) || 0, notes: x.notes })),
        beats: d.beats.map((b) => ({ position: b.position, background: b.bg, notes: b.cnotes }))
      }))
      msg = $_('copy.saved'); dlg.close(); detail = null; await load()
    } catch (e) { err = e.message } finally { busy = false }
  }

  async function archive() {
    busy = true; err = ''
    try { await call(`/copies/${detail.id}`, { method: 'DELETE' }); dlg.close(); detail = null; await load() }
    catch (e) { err = e.message } finally { busy = false }
  }

  async function openNew() {
    err = ''; pickId = ''; pickUrl = ''
    try { contents = (await call('/contents?limit=200')).contents } catch (e) { err = e.message }
    newDlg.showModal()
  }
  async function create() {
    busy = true; err = ''
    try {
      const body = pickUrl.trim() ? { url: pickUrl.trim() } : { content_id: Number(pickId) }
      const d = await call('/copies', json('POST', body))
      newDlg.close(); await load(); await open(d.id)
    } catch (e) { err = e.message } finally { busy = false }
  }

  const sec = (x) => (x === null || x === undefined ? '' : Number(x).toString())
  const bval = (b, k) => {
    const v = b[k]
    return v === null || v === undefined || v === '' ? null : String(v)
  }
  const filled = (it) => `${it.roles_filled}/${it.roles_total}`
</script>

{#if loading || busy}
  <progress class="progress progress-primary fixed left-0 right-0 top-0 z-50 h-1 w-full rounded-none"></progress>
{/if}

<div class="mb-5 flex items-center justify-between gap-3">
  <div>
    <h1 class="text-xl font-semibold">{$_('copy.title')}</h1>
    <div class="text-sm text-secondary">{$_('copy.sub')}</div>
  </div>
  <div class="flex items-center gap-3">
    <label class="flex cursor-pointer items-center gap-2 text-sm">
      <input type="checkbox" class="toggle toggle-sm" bind:checked={archived} />
      {$_('learning.show_archived')}
    </label>
    <span class="badge badge-lg">{total}</span>
    <button class="btn btn-primary btn-sm" onclick={openNew}>+ {$_('copy.new')}</button>
  </div>
</div>
{#if msg}<div class="alert alert-success alert-soft mb-3 py-2 text-sm">{msg}</div>{/if}
{#if err && !detail}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

<div class="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
  {#each items as it (it.id)}
    <div class="card border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body gap-2 p-4">
        <div class="flex items-start justify-between gap-2">
          <h2 class="text-base font-semibold">{it.title}</h2>
          <span class="badge badge-sm" class:badge-success={it.status === 'produced'} class:badge-warning={it.status === 'ready'}>{$_('copy.st_' + it.status)}</span>
        </div>
        <div class="text-xs text-secondary">{$_('copy.source')}: {it.source_title}</div>
        <div class="text-sm">{$_('copy.roles')} {filled(it)} · {$_('copy.backgrounds')} {it.beats_filled}/{it.beats_total}</div>
        <div class="card-actions mt-1 justify-end"><button class="btn btn-sm" onclick={() => open(it.id)}>{$_('copy.open')}</button></div>
      </div>
    </div>
  {:else}
    {#if !loading}<div class="col-span-full text-secondary">{$_('learning.empty')}</div>{/if}
  {/each}
</div>

<dialog bind:this={newDlg} class="modal">
  <div class="modal-box">
    <h3 class="mb-3 text-lg font-semibold">{$_('copy.new')}</h3>
    <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="c-pick">{$_('copy.pick_source')}</label>
    <select id="c-pick" class="select select-sm mb-3 mt-1 w-full" bind:value={pickId}>
      <option value="">—</option>
      {#each contents as c (c.id)}<option value={c.id}>{c.variant ? `[${c.variant}] ` : ''}{c.title}</option>{/each}
    </select>
    <label class="text-xs font-semibold uppercase tracking-wide text-secondary" for="c-url">{$_('copy.or_url')}</label>
    <input id="c-url" class="input input-sm mt-1 w-full" placeholder="https://…" bind:value={pickUrl} />
    {#if err}<div class="alert alert-error alert-soft mt-3 py-2 text-sm">{err}</div>{/if}
    <div class="modal-action">
      <form method="dialog"><button class="btn btn-sm">{$_('learning.cancel')}</button></form>
      <button class="btn btn-primary btn-sm" disabled={busy || (!pickId && !pickUrl.trim())} onclick={create}>{$_('copy.create')}</button>
    </div>
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>

<dialog bind:this={dlg} class="modal" onclose={() => (detail = null)}>
  <div class="modal-box w-11/12 max-w-7xl">
    {#if detail}
      <div class="mb-4 flex flex-wrap items-center gap-3">
        <input class="input input-sm min-w-0 flex-1 text-base font-semibold" bind:value={detail.title} />
        <select class="select select-sm w-36" bind:value={detail.status}>
          {#each ['draft', 'ready', 'produced'] as s (s)}<option value={s}>{$_('copy.st_' + s)}</option>{/each}
        </select>
      </div>
      <textarea class="textarea textarea-sm mb-4 w-full" rows="2" placeholder={$_('copy.notes')} bind:value={detail.notes}></textarea>

      <div class="grid gap-6 lg:grid-cols-[1fr_340px]">
        <div>
          <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">{$_('copy.roles_title')}</div>
          <div class="mb-1 text-xs text-secondary">{$_('copy.roles_hint')}</div>
          <div class="mb-5 flex flex-col gap-2">
            {#each detail.roles as r (r.role)}
              <div class="grid grid-cols-[140px_1fr_1fr] items-center gap-2 rounded border border-base-300 p-2 text-sm">
                <div><div class="font-semibold">{r.role}</div><div class="text-xs text-secondary">{r.original}</div></div>
                <select class="select select-sm w-full" bind:value={r.actor}>
                  <option value="">{$_('copy.no_actor')}</option>
                  {#each actors as a (a.id)}<option value={a.id}>{a.name}</option>{/each}
                </select>
                <input class="input input-sm w-full" placeholder={$_('copy.role_notes')} bind:value={r.notes} />
              </div>
            {/each}
          </div>

          <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">{$_('copy.beats_title')} ({detail.beats.length})</div>
          <div class="mb-1 text-xs text-secondary">{$_('copy.beats_hint')}</div>
          <div class="flex flex-col gap-3">
            {#each detail.beats as b, i (b.position)}
              <div class="rounded-lg border border-base-300 p-3">
                <div class="mb-2 flex items-center gap-2 text-sm font-semibold">
                  <span class="badge badge-primary">#{i + 1}</span>
                  <span>{sec(b.start_sec)}{b.end_sec !== null && b.end_sec !== b.start_sec ? `-${sec(b.end_sec)}` : ''} s</span>
                </div>
                <dl class="mb-2 grid grid-cols-[150px_1fr] gap-x-3 gap-y-0.5 text-sm">
                  {#each BEAT_FIELDS as k (k)}
                    {#if bval(b, k)}<dt class="text-secondary">{k.replace(/_/g, ' ')}</dt><dd class="whitespace-pre-line break-words">{bval(b, k)}</dd>{/if}
                  {/each}
                  {#if b.elements}<dt class="text-secondary">elements</dt><dd class="break-words text-xs">{JSON.stringify(b.elements)}</dd>{/if}
                </dl>
                <input class="input input-sm mb-1 w-full" placeholder={$_('copy.new_bg')} bind:value={b.bg} />
                <input class="input input-sm w-full" placeholder={$_('copy.beat_notes')} bind:value={b.cnotes} />
              </div>
            {/each}
          </div>
        </div>

        <div>
          {#if detail.source.storyboard_asset_id}
            <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">Storyboard</div>
            <a href={`/library/${detail.source.storyboard_asset_id}/file`} target="_blank" rel="noopener noreferrer">
              <img class="mb-4 w-full rounded border border-base-300" src={`/library/${detail.source.storyboard_asset_id}/file`} alt="storyboard" />
            </a>
          {/if}
          <div class="mb-2 text-base font-semibold">{$_('copy.source_breakdown')}: {detail.source.title}</div>
          <ContentSheet c={detail.source} />
          {#if detail.source.transcript}
            <details class="mt-3"><summary class="cursor-pointer text-sm">{$_('contents.transcript')}</summary>
              <p class="mt-2 whitespace-pre-line rounded bg-base-200 p-3 text-sm">{detail.source.transcript}</p></details>
          {/if}
        </div>
      </div>

      {#if err}<div class="alert alert-error alert-soft mt-3 py-2 text-sm">{err}</div>{/if}
      <div class="modal-action">
        <button class="btn btn-sm btn-soft" disabled={busy} onclick={archive}>{$_('learning.archive')}</button>
        <button class="btn btn-sm" disabled={busy} onclick={() => dlg.close()}>{$_('learning.cancel')}</button>
        <button class="btn btn-primary btn-sm" disabled={busy || !detail.title.trim()} onclick={save}>{$_('learning.save')}</button>
      </div>
    {/if}
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>
