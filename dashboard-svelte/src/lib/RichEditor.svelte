<script>
  import { onMount, onDestroy } from 'svelte'
  import { Editor } from '@tiptap/core'
  import StarterKit from '@tiptap/starter-kit'

  // value is HTML. The server sanitizes it again on save.
  let { value = $bindable(''), placeholder = '' } = $props()

  let el
  let editor = $state.raw(null)
  let tick = $state(0) // bumps on every transaction so toolbar active states re-render

  onMount(() => {
    editor = new Editor({
      element: el,
      extensions: [StarterKit.configure({ link: { openOnClick: false, autolink: true } })],
      content: value,
      editorProps: { attributes: { class: 'rich min-h-48 max-h-[50vh] overflow-y-auto p-3 outline-none', 'data-placeholder': placeholder } },
      onUpdate: ({ editor }) => { value = editor.isEmpty ? '' : editor.getHTML() },
      onTransaction: () => { tick++ }
    })
  })
  onDestroy(() => editor?.destroy())

  const is = (name, attrs) => (tick, editor?.isActive(name, attrs))
  const run = (fn) => () => fn(editor.chain().focus()).run()

  function setLink() {
    const prev = editor.getAttributes('link').href || ''
    const url = prompt('URL', prev)
    if (url === null) return
    if (url === '') editor.chain().focus().extendMarkRange('link').unsetLink().run()
    else editor.chain().focus().extendMarkRange('link').setLink({ href: url }).run()
  }

  const BTN = 'btn btn-xs btn-ghost'
</script>

<div class="rounded-lg border border-base-content/25 bg-base-100">
  <div class="flex flex-wrap gap-1 border-b border-base-content/15 p-1.5">
    <button type="button" class={BTN} class:btn-active={is('bold')} onclick={run((c) => c.toggleBold())} title="Bold"><b>B</b></button>
    <button type="button" class={BTN} class:btn-active={is('italic')} onclick={run((c) => c.toggleItalic())} title="Italic"><i>I</i></button>
    <button type="button" class={BTN} class:btn-active={is('underline')} onclick={run((c) => c.toggleUnderline())} title="Underline"><u>U</u></button>
    <button type="button" class={BTN} class:btn-active={is('strike')} onclick={run((c) => c.toggleStrike())} title="Strike"><s>S</s></button>
    <span class="mx-1 w-px bg-base-content/15"></span>
    <button type="button" class={BTN} class:btn-active={is('heading', { level: 2 })} onclick={run((c) => c.toggleHeading({ level: 2 }))} title="Heading 2">H2</button>
    <button type="button" class={BTN} class:btn-active={is('heading', { level: 3 })} onclick={run((c) => c.toggleHeading({ level: 3 }))} title="Heading 3">H3</button>
    <button type="button" class={BTN} class:btn-active={is('bulletList')} onclick={run((c) => c.toggleBulletList())} title="Bullet list">• List</button>
    <button type="button" class={BTN} class:btn-active={is('orderedList')} onclick={run((c) => c.toggleOrderedList())} title="Numbered list">1. List</button>
    <button type="button" class={BTN} class:btn-active={is('blockquote')} onclick={run((c) => c.toggleBlockquote())} title="Quote">“ ”</button>
    <button type="button" class={BTN} class:btn-active={is('code')} onclick={run((c) => c.toggleCode())} title="Inline code">&lt;/&gt;</button>
    <button type="button" class={BTN} class:btn-active={is('codeBlock')} onclick={run((c) => c.toggleCodeBlock())} title="Code block">{'{ }'}</button>
    <button type="button" class={BTN} class:btn-active={is('link')} onclick={setLink} title="Link">Link</button>
    <button type="button" class={BTN} onclick={run((c) => c.setHorizontalRule())} title="Divider">―</button>
    <span class="mx-1 w-px bg-base-content/15"></span>
    <button type="button" class={BTN} onclick={run((c) => c.undo())} title="Undo">↶</button>
    <button type="button" class={BTN} onclick={run((c) => c.redo())} title="Redo">↷</button>
  </div>
  <div bind:this={el}></div>
</div>
