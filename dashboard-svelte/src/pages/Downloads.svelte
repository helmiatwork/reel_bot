<script>
  import { onMount } from 'svelte'
  import { _ } from 'svelte-i18n'

  let jobs = $state([])
  let text = $state('')
  let withVideo = $state(true)
  let pasteKind = $state('video')
  let chanUrl = $state('')
  let chanLimit = $state(50)
  let busy = $state(false)
  let msg = $state('')
  let err = $state('')

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }
  const json = (method, body) => ({ method, headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) })

  async function load() {
    try { jobs = (await call('/downloads')).jobs } catch (e) { err = e.message }
  }

  async function act(fn, ok) {
    busy = true; err = ''; msg = ''
    try { const r = await fn(); msg = ok ? ok(r) : ''; await load(); return true }
    catch (e) { err = e.message; return false } finally { busy = false }
  }

  const send = async () => {
    const urls = text.split('\n')
    if (await act(() => call('/downloads', json('POST', { urls, kind: pasteKind })), (r) => `${r.jobs.length} ${$_('downloads.sent')}`)) text = ''
  }

  const importChannel = async () => {
    if (await act(() => call('/channels', json('POST', { url: chanUrl, limit: Number(chanLimit), kind: withVideo ? 'video' : 'audio' })),
      (r) => $_('downloads.channel_done', { values: { queued: r.queued, skipped: r.skipped } }))) chanUrl = ''
  }

  const BADGE = { queued: 'badge-ghost', running: 'badge-info', done: 'badge-success', failed: 'badge-error' }
  const active = $derived(jobs.some((j) => j.status === 'queued' || j.status === 'running'))
  const failed = $derived(jobs.some((j) => j.status === 'failed'))

  onMount(() => {
    load()
    const t = setInterval(load, 3000)
    return () => clearInterval(t)
  })
</script>

<div class="mx-auto max-w-4xl space-y-4">
  <div>
    <h1 class="text-xl font-bold">{$_('downloads.title')}</h1>
    <p class="text-sm text-secondary">{$_('downloads.sub')}</p>
  </div>

  {#if err}<div class="alert alert-error">{err}</div>{/if}
  {#if msg}<div class="alert alert-success">{msg}</div>{/if}

  <label class="flex cursor-pointer items-center gap-3 px-1">
    <input type="checkbox" class="toggle toggle-primary toggle-sm" bind:checked={withVideo} />
    <span class="text-sm">{$_('downloads.include_video')} <span class="text-secondary">{$_('downloads.include_video_hint')}</span></span>
  </label>

  <div class="card bg-base-100 p-4 shadow-sm">
    <h2 class="mb-1 font-semibold">{$_('downloads.channel_title')}</h2>
    <p class="mb-3 text-sm text-secondary">{$_('downloads.channel_sub')}</p>
    <div class="flex flex-wrap items-center gap-3">
      <input class="input input-bordered input-sm min-w-64 flex-1" placeholder="https://www.youtube.com/@channel" aria-label={$_('downloads.channel_url')} bind:value={chanUrl} />
      <label class="flex items-center gap-2 text-sm">{$_('downloads.channel_limit')}
        <input type="number" min="1" max="500" class="input input-bordered input-sm w-20" bind:value={chanLimit} />
      </label>
      <button class="btn btn-primary btn-sm" disabled={busy || !chanUrl.trim()} onclick={importChannel}>{$_('downloads.channel_send')}</button>
    </div>
  </div>

  <div class="card bg-base-100 p-4 shadow-sm">
    <textarea class="textarea textarea-bordered h-40 w-full font-mono text-sm" placeholder="https://…" aria-label={$_('downloads.urls')} bind:value={text}></textarea>
    <div class="mt-3 flex items-center gap-3">
      <select class="select select-bordered select-sm w-32" aria-label={$_('downloads.kind')} bind:value={pasteKind}>
        <option value="video">{$_('downloads.video')}</option>
        <option value="audio">{$_('downloads.audio')}</option>
        <option value="image">{$_('downloads.image')}</option>
      </select>
      <button class="btn btn-primary btn-sm" disabled={busy || !text.trim()} onclick={send}>{$_('downloads.send')}</button>
      <div class="flex-1"></div>
      <button class="btn btn-ghost btn-sm" disabled={busy || !failed} onclick={() => act(() => call('/downloads/retry', { method: 'POST' }))}>{$_('downloads.retry')}</button>
      <button class="btn btn-ghost btn-sm" disabled={busy || jobs.every((j) => j.status === 'queued' || j.status === 'running')} onclick={() => act(() => call('/downloads', { method: 'DELETE' }))}>{$_('downloads.clear')}</button>
    </div>
  </div>

  <div class="card overflow-x-auto bg-base-100 shadow-sm">
    <table class="table table-sm">
      <tbody>
        {#each jobs as j (j.id)}
          <tr>
            <td class="w-28"><span class="badge {BADGE[j.status]}" class:animate-pulse={j.status === 'running'}>{$_('downloads.' + j.status)}</span></td>
            <td class="max-w-md">
              <div class="truncate" title={j.url}>{j.title || j.url}</div>
              {#if j.channel || j.job_type === 'transcribe'}<div class="text-xs text-secondary">{j.job_type === 'transcribe' ? $_('downloads.transcript_job') : j.channel}</div>{/if}
            </td>
            <td class="text-xs text-error">{j.error}</td>
          </tr>
        {:else}
          <tr><td class="text-center text-secondary">{$_('downloads.empty')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
</div>
