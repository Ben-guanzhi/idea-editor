import { useEffect, useRef, useState } from 'react'

interface PromptDialogProps {
  title: string
  label: string
  initial: string
  confirmLabel?: string
  onSubmit: (value: string) => void
  onCancel: () => void
}

/** Small in-app text prompt: window.prompt is not reliably available in WebView2. */
export function PromptDialog({
  title,
  label,
  initial,
  confirmLabel = 'OK',
  onSubmit,
  onCancel,
}: PromptDialogProps) {
  const [value, setValue] = useState(initial)
  const inputRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    inputRef.current?.focus()
    inputRef.current?.select()
  }, [])

  return (
    <div className="modal-backdrop" onClick={onCancel}>
      <form
        className="modal"
        onClick={event => event.stopPropagation()}
        onSubmit={event => {
          event.preventDefault()
          const trimmed = value.trim()
          if (trimmed) onSubmit(trimmed)
        }}
      >
        <div className="panel-title">{title}</div>
        <label>
          {label}
          <input
            ref={inputRef}
            value={value}
            spellCheck={false}
            onChange={event => setValue(event.target.value)}
            onKeyDown={event => {
              if (event.key === 'Escape') {
                event.preventDefault()
                onCancel()
              }
            }}
          />
        </label>
        <div className="modal-actions">
          <button type="button" onClick={onCancel}>
            Cancel
          </button>
          <button type="submit" disabled={!value.trim()}>
            {confirmLabel}
          </button>
        </div>
      </form>
    </div>
  )
}
