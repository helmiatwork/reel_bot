<script>
  import { onMount } from 'svelte'
  import { _ } from 'svelte-i18n'

  let { search = '' } = $props()

  let items = $state([])
  let total = $state(0)
  let emotion = $state('')
  let minScore = $state(0)
  let analyzed = $state('')
  let loading = $state(true)
  let err = $state('')
  let msg = $state('')

  async function call(path, opts) {
    const r = await fetch(path, opts)
    const body = await r.json().catch(() => ({}))
    if (!r.ok) throw new Error(body.detail || `HTTP ${r.status}`)
    return body
  }

  async function load() {
    try {
      const p = new URLSearchParams({ q: search, emotion: emotion.trim(), min_score: minScore || '', analyzed, limit: 100 })
      const r = await call(`/intel?${p}`)
      items = r.items; total = r.total; err = ''
    } catch (e) { err = e.message } finally { loading = false }
  }

  let t
  $effect(() => {
    search; emotion; minScore; analyzed
    clearTimeout(t)
    t = setTimeout(load, 250)
  })
  onMount(() => { const i = setInterval(load, 5000); return () => clearInterval(i) })

  async function transcribe(id) {
    err = ''; msg = ''
    try { await call(`/intel/${id}/transcribe`, { method: 'POST' }); msg = $_('emotions.queued'); await load() } catch (e) { err = e.message }
  }

  const mmss = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`
  const TSTATUS = { none: 'badge-ghost', done: 'badge-success', failed: 'badge-error' }
</script>

<div class="mx-auto max-w-5xl space-y-4">
  <div>
    <h1 class="text-xl font-bold">{$_('emotions.title')}</h1>
    <p class="text-sm text-secondary">{$_('emotions.sub')}</p>
  </div>

  {#if err}<div class="alert alert-error">{err}</div>{/if}
  {#if msg}<div class="alert alert-success">{msg}</div>{/if}

  <div class="card flex-row flex-wrap items-center gap-3 bg-base-100 p-4 shadow-sm">
    <input class="input input-bordered input-sm w-44" placeholder={$_('emotions.emotion_ph')} aria-label={$_('emotions.emotion')} bind:value={emotion} />
    <label class="flex items-center gap-2 text-sm">{$_('emotions.min_score')}
      <input type="range" min="0" max="100" step="10" class="range range-xs w-32" bind:value={minScore} /> {minScore}
    </label>
    <select class="select select-sm select-bordered" aria-label={$_('emotions.analysis')} bind:value={analyzed}>
      <option value="">{$_('emotions.all')}</option>
      <option value="yes">{$_('emotions.analyzed')}</option>
      <option value="no">{$_('emotions.not_analyzed')}</option>
    </select>
    <div class="flex-1"></div>
    <span class="text-sm text-secondary">{total}</span>
  </div>

  <div class="space-y-3">
    {#each items as v (v.asset_id)}
      <div class="card bg-base-100 p-4 shadow-sm">
        <div class="flex items-start gap-3">
          <div class="min-w-0 flex-1">
            <div class="truncate font-semibold" title={v.title}>{v.title || v.url}</div>
            <div class="text-xs text-secondary">{v.channel}{v.duration_sec ? ` · ${mmss(v.duration_sec)}` : ''}</div>
          </div>
          {#if v.emotion}
            <div class="text-right">
              <span class="badge badge-primary">{v.emotion}</span>
              <div class="mt-1 text-lg font-bold leading-none">{v.emotion_score}<span class="text-xs font-normal text-secondary">/100</span></div>
            </div>
          {:else}
            <span class="badge badge-ghost">{$_('emotions.not_analyzed')}</span>
          {/if}
        </div>

        {#if v.analysis}<p class="mt-2 text-sm">{v.analysis}</p>{/if}
        {#if v.emotions?.length}
          <div class="mt-2 flex flex-wrap gap-1">
            {#each v.emotions as e}<span class="badge badge-outline badge-sm">{e.name} {e.score}</span>{/each}
          </div>
        {/if}
        {#if v.key_moments?.length}
          <details class="mt-2 text-sm">
            <summary class="cursor-pointer text-secondary">{$_('emotions.moments')} ({v.key_moments.length})</summary>
            <ul class="mt-1 space-y-1">
              {#each v.key_moments as m}<li><span class="font-mono text-xs">{mmss(m.start_sec)}–{mmss(m.end_sec)}</span> <span class="badge badge-ghost badge-sm">{m.emotion}</span> {m.note}</li>{/each}
            </ul>
          </details>
        {/if}

        <div class="mt-3 flex flex-wrap items-center gap-2">
          <span class="badge badge-sm {TSTATUS[v.transcript_status]}">{$_('emotions.transcript')}: {$_('emotions.t_' + v.transcript_status)}{v.transcript_source ? ` (${v.transcript_source})` : ''}</span>
          {#if v.transcript_error}<span class="text-xs text-error">{v.transcript_error}</span>{/if}
          <div class="flex-1"></div>
          {#if v.transcript_status === 'done'}
            {#each ['txt', 'srt', 'json'] as f}
              <a class="btn btn-ghost btn-xs" href={`/library/${v.asset_id}/transcript?format=${f}`} download>{f}</a>
            {/each}
          {:else}
            <button class="btn btn-ghost btn-xs" onclick={() => transcribe(v.asset_id)}>{$_('emotions.transcribe')}</button>
          {/if}
        </div>
      </div>
    {:else}
      <div class="card bg-base-100 p-6 text-center text-secondary shadow-sm">{loading ? '…' : $_('emotions.empty')}</div>
    {/each}
  </div>
</div>
