<script>
  import { onMount } from 'svelte'
  import { _, locale } from 'svelte-i18n'
  import { setLang } from './lib/i18n.js'
  import Library from './pages/Library.svelte'
  import Learning from './pages/Learning.svelte'
  import Copies from './pages/Copies.svelte'
  import Productions from './pages/Productions.svelte'
  import RenderQueue from './pages/RenderQueue.svelte'
  import Actors from './pages/Actors.svelte'
  import Downloads from './pages/Downloads.svelte'
  import Emotions from './pages/Emotions.svelte'

  const PAGES = ['library', 'learning-social', 'learning-competitor', 'content-types', 'copy', 'productions', 'render-queue', 'actors', 'downloads', 'emotions']
  const fromHash = () => { const h = location.hash.slice(1); return PAGES.includes(h) ? h : 'library' }
  let current = $state(fromHash())
  let productionFocus = $state(null) // production the queue asked to open on the Productions page
  const go = (p) => { productionFocus = null; current = p; location.hash = p }
  const openProduction = (id) => { go('productions'); productionFocus = id }

  let isDark = $state(false)
  let search = $state('')

  function applyTheme(dark) {
    document.documentElement.dataset.theme = dark ? 'reelbot-dark' : 'reelbot'
  }

  function toggleTheme() {
    isDark = !isDark
    applyTheme(isDark)
    try { localStorage.setItem('reelbot-theme', isDark ? 'dark' : 'light') } catch {}
  }

  onMount(() => {
    const onHash = () => (current = fromHash())
    addEventListener('hashchange', onHash)
    let saved = null
    try { saved = localStorage.getItem('reelbot-theme') } catch {}
    isDark = saved ? saved === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches
    applyTheme(isDark)
    return () => removeEventListener('hashchange', onHash)
  })

  const toggleFullscreen = () => (document.fullscreenElement ? document.exitFullscreen() : document.documentElement.requestFullscreen())
</script>

<div class="flex min-h-screen bg-base-200 text-base-content max-md:flex-col">
  <aside class="flex w-64 shrink-0 flex-col border-r border-base-300 bg-base-100 max-md:w-full">
    <div class="px-6 py-5 text-2xl font-extrabold tracking-wide text-primary">reel<span class="text-accent">bot</span></div>
    <ul class="menu w-full flex-1 px-3">
      <li>
        <a class:menu-active={current === 'library'} onclick={() => go('library')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m22 8-6 4 6 4V8z"/><rect x="2" y="6" width="14" height="12" rx="2"/></svg>
          {$_('nav.library')}
        </a>
      </li>
      <li>
        <details open>
          <summary>
            <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z"/><path d="M22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z"/></svg>
            {$_('nav.learning')}
          </summary>
          <ul>
            <li><a class:menu-active={current === 'learning-social'} onclick={() => go('learning-social')}>{$_('nav.from_social')}</a></li>
            <li><a class:menu-active={current === 'learning-competitor'} onclick={() => go('learning-competitor')}>{$_('nav.from_competitor')}</a></li>
          </ul>
        </details>
      </li>
      <li>
        <a class:menu-active={current === 'content-types'} onclick={() => go('content-types')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></svg>
          {$_('nav.content_types')}
        </a>
      </li>
      <li>
        <a class:menu-active={current === 'copy'} onclick={() => go('copy')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>
          {$_('nav.copy')}
        </a>
      </li>
      <li>
        <a class:menu-active={current === 'productions'} onclick={() => go('productions')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 3v18l15-9z"/></svg>
          {$_('nav.productions')}
        </a>
      </li>
      <li>
        <a class:menu-active={current === 'render-queue'} onclick={() => go('render-queue')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 6h13M3 12h13M3 18h9"/><path d="m17 15 3 3 3-3M20 18V9"/></svg>
          {$_('nav.render_queue')}
        </a>
      </li>
      <li>
        <a class:menu-active={current === 'actors'} onclick={() => go('actors')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/></svg>
          {$_('nav.actors')}
        </a>
      </li>
      <li>
        <a class:menu-active={current === 'emotions'} onclick={() => go('emotions')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M8 14s1.5 2 4 2 4-2 4-2"/><path d="M9 9h.01M15 9h.01"/></svg>
          {$_('nav.emotions')}
        </a>
      </li>
      <li>
        <a class:menu-active={current === 'downloads'} onclick={() => go('downloads')}>
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/><path d="M12 15V3"/></svg>
          {$_('nav.downloads')}
        </a>
      </li>
    </ul>
    <div class="border-t border-base-300 p-4">
      <div class="join flex justify-center">
        <button class="btn btn-xs join-item" class:btn-neutral={$locale === 'id'} onclick={() => setLang('id')}>ID</button>
        <button class="btn btn-xs join-item" class:btn-neutral={$locale === 'en'} onclick={() => setLang('en')}>EN</button>
      </div>
    </div>
  </aside>

  <main class="flex min-w-0 flex-1 flex-col">
    <header class="sticky top-0 z-10 flex h-16 shrink-0 items-center gap-4 border-b border-base-300 bg-base-100 px-6">
      <label class="input input-sm w-full max-w-sm bg-base-200">
        <svg class="size-4 opacity-50" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m21 21-4.3-4.3"/></svg>
        <input type="search" placeholder={$_('app.search_placeholder')} aria-label={$_('app.search_aria')} bind:value={search} />
      </label>
      <div class="flex-1"></div>
      <button class="btn btn-ghost btn-sm btn-circle" title={$_('app.fullscreen')} onclick={toggleFullscreen} aria-label={$_('app.fullscreen')}>
        <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/></svg>
      </button>
      <button class="btn btn-ghost btn-sm btn-circle" title={$_('app.change_theme')} onclick={toggleTheme} aria-label={$_('app.change_theme')}>
        {#if isDark}
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4 12H2M22 12h-2M5 5l1.5 1.5M17.5 17.5 19 19M19 5l-1.5 1.5M6.5 17.5 5 19"/></svg>
        {:else}
          <svg class="size-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.8A9 9 0 1 1 11.2 3 7 7 0 0 0 21 12.8Z"/></svg>
        {/if}
      </button>
      <div class="divider divider-horizontal mx-0"></div>
      <div class="flex items-center gap-2">
        <div class="avatar avatar-placeholder"><div class="size-9 rounded-full bg-linear-to-br from-primary to-accent text-sm font-semibold text-white">H</div></div>
        <div class="leading-tight">
          <div class="text-sm font-semibold">Helmi</div>
          <div class="text-xs text-secondary">{$_('app.owner')}</div>
        </div>
      </div>
    </header>

    <div class="flex-1 p-6">
      {#if current === 'library'}<Library {search} />
      {:else if current === 'learning-social'}<Learning source="social_media" {search} />
      {:else if current === 'content-types'}<Learning source="content_type" {search} />
      {:else if current === 'copy'}<Copies {search} />
      {:else if current === 'productions'}<Productions {search} focusId={productionFocus} />
      {:else if current === 'render-queue'}<RenderQueue onOpenProduction={openProduction} />
      {:else if current === 'actors'}<Actors {search} />
      {:else if current === 'downloads'}<Downloads />
      {:else if current === 'emotions'}<Emotions {search} />
      {:else}<Learning source="competitor" {search} />{/if}
    </div>
  </main>
</div>
