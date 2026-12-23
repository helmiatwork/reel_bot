<script>
  import { _ } from 'svelte-i18n'
  import ContentSheet from './ContentSheet.svelte'

  let { typeId, typeTitle = '', onchange = () => {} } = $props()

  let dialog
  let items = $state([])
  let total = $state(0)
  let detail = $state(null)
  let loading = $state(false)
  let busy = $state(false)
  let err = $state('')
  let showTranscript = $state(false)

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }

  async function load() {
    loading = true; err = ''
    try {
      const r = await call(`/contents?content_type_id=${typeId}&limit=200`)
      items = r.contents; total = r.total
    } catch (e) { err = e.message } finally { loading = false }
  }

  export function open() { detail = null; dialog.showModal(); load() }

  async function show(id) {
    busy = true; err = ''; showTranscript = false
    try { detail = await call(`/contents/${id}`) } catch (e) { err = e.message } finally { busy = false }
  }

  async function archive() {
    busy = true; err = ''
    try { await call(`/contents/${detail.id}`, { method: 'DELETE' }); detail = null; await load(); onchange() }
    catch (e) { err = e.message } finally { busy = false }
  }

  const sec = (x) => (x === null || x === undefined ? '' : Number(x).toString())
</script>

<dialog bind:this={dialog} class="modal" onclose={() => (detail = null)}>
  <div class="modal-box w-11/12 max-w-6xl">
    <div class="mb-3 flex items-center justify-between gap-3">
      <h3 class="text-lg font-semibold">
        {#if detail}<button class="btn btn-ghost btn-sm" onclick={() => (detail = null)}>‹ {$_('contents.back')}</button>{/if}
        {$_('contents.title')}: {typeTitle}
      </h3>
      <span class="badge badge-lg">{total}</span>
    </div>
    {#if err}<div class="alert alert-error alert-soft mb-3 py-2 text-sm">{err}</div>{/if}

    {#if !detail}
      {#if loading}<div class="skeleton h-24 w-full"></div>{/if}
      {#if !loading && items.length === 0}<div class="text-secondary">{$_('contents.empty')}</div>{/if}
      <div class="flex flex-col gap-2">
        {#each items as it (it.id)}
          <div class="flex flex-wrap items-center gap-3 rounded-lg border border-base-300 p-3">
            {#if it.variant}<span class="badge badge-primary">{it.variant}</span>{/if}
            <div class="min-w-0 flex-1">
              <div class="truncate font-semibold">{it.title}</div>
              <div class="text-xs text-secondary">
                {[it.channel, it.duration_sec ? `${sec(it.duration_sec)} s` : '', it.hook_type, it.flow_type, `${it.beat_count} beat`].filter(Boolean).join(' · ')}
              </div>
            </div>
            <button class="btn btn-sm" disabled={busy} onclick={() => show(it.id)}>{$_('contents.detail')}</button>
          </div>
        {/each}
      </div>
    {:else}
      <div class="mb-3">
        <div class="text-xl font-semibold">{#if detail.variant}<span class="badge badge-primary mr-2">{detail.variant}</span>{/if}{detail.title}</div>
        {#if detail.url && /^https?:\/\//i.test(detail.url)}<a class="link text-sm" href={detail.url} target="_blank" rel="noopener noreferrer">{detail.url}</a>{/if}
      </div>
      <div class="grid gap-4 lg:grid-cols-[1fr_320px]">
        <div class="flex flex-col gap-4">
          <ContentSheet c={detail} />
        </div>
        <div>
          {#if detail.storyboard_asset_id}
            <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">Storyboard</div>
            <a href={`/library/${detail.storyboard_asset_id}/file`} target="_blank" rel="noopener noreferrer">
              <img class="w-full rounded border border-base-300" src={`/library/${detail.storyboard_asset_id}/file`} alt="storyboard" />
            </a>
          {/if}
        </div>
      </div>

      {#if detail.beats.length}
        <div class="mb-1 mt-5 text-xs font-semibold uppercase tracking-wide text-secondary">{$_('contents.beats')} ({detail.beats.length})</div>
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead><tr><th>#</th><th>{$_('contents.time')}</th><th>{$_('contents.purpose')}</th><th>{$_('contents.narration')}</th><th>{$_('contents.caption')}</th><th>{$_('contents.scene')}</th></tr></thead>
            <tbody>
              {#each detail.beats as b, i (b.id)}
                <tr>
                  <td>{i + 1}</td>
                  <td class="whitespace-nowrap">{sec(b.start_sec)}{b.end_sec !== null && b.end_sec !== b.start_sec ? `-${sec(b.end_sec)}` : ''} s</td>
                  <td>{b.purpose ?? ''}</td><td>{b.narration ?? ''}</td><td>{b.caption ?? ''}</td><td>{b.scene ?? ''}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}

      {#if detail.transcript}
        <button class="btn btn-sm btn-ghost mt-4" onclick={() => (showTranscript = !showTranscript)}>{$_('contents.transcript')} {showTranscript ? '▴' : '▾'}</button>
        {#if showTranscript}<p class="mt-2 whitespace-pre-line rounded bg-base-200 p-3 text-sm">{detail.transcript}</p>{/if}
      {/if}

      <div class="modal-action">
        <button class="btn btn-sm btn-soft" disabled={busy} onclick={archive}>{$_('learning.archive')}</button>
      </div>
    {/if}
    {#if !detail}<div class="modal-action"><form method="dialog"><button class="btn btn-sm">{$_('learning.close')}</button></form></div>{/if}
  </div>
  <form method="dialog" class="modal-backdrop"><button aria-label="close">close</button></form>
</dialog>
