<script>
  import { _ } from 'svelte-i18n'
  let { c } = $props()

  const SECTIONS = [
    ['source', ['platform', 'url', 'channel', 'channel_url', 'published_at', 'views', 'likes', 'comments', 'shares', 'tags', 'post_caption']],
    ['technical', ['duration_sec', 'size', 'fps', 'has_audio', 'loudness_lufs', 'max_silence_sec', 'shot_count', 'avg_shot_sec']],
    ['narration', ['narration_kind', 'narration_voice', 'narration_person', 'narration_lang', 'word_count', 'words_per_sec', 'transcript_source']],
    ['structure', ['premise', 'hook_type', 'hook_text', 'flow_type', 'ending_type', 'cta_text', 'is_loop', 'twist']],
    ['visual', ['source_mix', 'characters', 'backgrounds', 'fixed_title', 'title_style', 'caption_style', 'color_palette', 'watermark', 'editing_style']],
    ['audio', ['music', 'sfx', 'original_audio_kept']],
    ['notes', ['works', 'risks', 'notes']]
  ]
  const label = (k) => k.replace(/_/g, ' ')
  export function value(d, k) {
    if (k === 'size') return d.width && d.height ? `${d.width}×${d.height}` : null
    const v = d[k]
    if (v === null || v === undefined || v === '' || (Array.isArray(v) && v.length === 0)) return null
    if (typeof v === 'boolean') return v ? '✓' : '✗'
    if (Array.isArray(v)) return v.join(', ')
    if (typeof v === 'object') return JSON.stringify(v)
    return String(v)
  }
  const safeUrl = (u) => typeof u === 'string' && /^https?:\/\//i.test(u)
</script>

<div class="flex flex-col gap-4">
  {#each SECTIONS as [name, keys] (name)}
    {@const rows = keys.map((k) => [k, value(c, k)]).filter(([, v]) => v !== null)}
    {#if rows.length}
      <section>
        <div class="mb-1 text-xs font-semibold uppercase tracking-wide text-secondary">{$_('contents.sec_' + name)}</div>
        <dl class="grid grid-cols-[170px_1fr] gap-x-3 gap-y-1 text-sm">
          {#each rows as [k, v] (k)}
            <dt class="text-secondary">{label(k)}</dt>
            <dd class="whitespace-pre-line break-words">
              {#if (k === 'url' || k === 'channel_url') && safeUrl(v)}<a class="link" href={v} target="_blank" rel="noopener noreferrer">{v}</a>{:else}{v}{/if}
            </dd>
          {/each}
        </dl>
      </section>
    {/if}
  {/each}
</div>
