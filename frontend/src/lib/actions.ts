import { useEffect, useRef } from 'react'

/** One user-invokable command: shown in the palette and bound to a shortcut. */
export interface ActionDef {
  id: string
  title: string
  category?: string
  /** Display and match string, e.g. "Ctrl+Shift+P". */
  keybinding?: string
  /** False hides the action from shortcuts and greys it out in the palette. */
  when?: () => boolean
  run: () => void | Promise<void>
}

interface ParsedBinding {
  key: string
  ctrl: boolean
  shift: boolean
  alt: boolean
}

// "Left" in a binding is "ArrowLeft" in a DOM KeyboardEvent, and so on.
const KEY_ALIASES: Record<string, string> = {
  left: 'arrowleft',
  right: 'arrowright',
  up: 'arrowup',
  down: 'arrowdown',
  esc: 'escape',
  del: 'delete',
}

export function parseKeybinding(binding: string): ParsedBinding {
  const parts = binding.split('+').map(part => part.trim())
  const rawKey = (parts.pop() ?? '').toLowerCase()
  const key = KEY_ALIASES[rawKey] ?? rawKey
  return {
    key,
    ctrl: parts.some(part => /^(ctrl|cmd|meta|command)$/i.test(part)),
    shift: parts.some(part => /^shift$/i.test(part)),
    alt: parts.some(part => /^alt|option$/i.test(part)),
  }
}

function eventMatches(binding: ParsedBinding, event: KeyboardEvent): boolean {
  if (event.key.toLowerCase() !== binding.key) return false
  if ((event.ctrlKey || event.metaKey) !== binding.ctrl) return false
  if (event.shiftKey !== binding.shift) return false
  if (event.altKey !== binding.alt) return false
  return true
}

export function isAvailable(action: ActionDef): boolean {
  return action.when ? action.when() : true
}

/**
 * Single global keyboard listener driven by the action registry, instead of one
 * ad-hoc listener per feature.
 */
export function useKeybindings(actions: ActionDef[], suspended: boolean) {
  const actionsRef = useRef(actions)
  actionsRef.current = actions

  useEffect(() => {
    if (suspended) return
    const onKeyDown = (event: KeyboardEvent) => {
      for (const action of actionsRef.current) {
        if (!action.keybinding) continue
        if (!eventMatches(parseKeybinding(action.keybinding), event)) continue
        // Swallow the chord even when the action is unavailable, so the webview
        // never falls through to its own Ctrl+S / Ctrl+W handling.
        event.preventDefault()
        if (!isAvailable(action)) return
        event.stopPropagation()
        void action.run()
        return
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [suspended])
}
