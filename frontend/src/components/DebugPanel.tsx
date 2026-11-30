import { useEffect, useState } from 'react'
import { Events } from '@wailsio/runtime'
import * as IDEService from '../../bindings/github.com/example/idea-editor/ideservice'

interface DebugPanelProps {
  projectPath: string
}

export function DebugPanel({ projectPath }: DebugPanelProps) {
  const [running, setRunning] = useState(false)
  const [output, setOutput] = useState('')
  const [error, setError] = useState('')

  useDebugOutput(setOutput)

  const toggle = async () => {
    try {
      if (running) {
        await IDEService.StopDebug()
        setRunning(false)
      } else {
        setOutput('')
        await IDEService.StartDebug(projectPath || '.')
        setRunning(true)
      }
      setError('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setRunning(false)
    }
  }

  return (
    <div className="debug-panel">
      <div className="debug-header">
        <span>Debug (JVM attach / log mode)</span>
        <button onClick={toggle}>{running ? 'Stop' : 'Start'}</button>
      </div>
      <p className="panel-hint">
        Breakpoints are not honoured yet: this only attaches the JVM debug port and streams
        its output.
      </p>
      {error && <p className="panel-error">{error}</p>}
      <div className="run-output">
        {output ? <pre>{output}</pre> : <p>No debug output yet</p>}
      </div>
    </div>
  )
}

function useDebugOutput(push: (update: (prev: string) => string) => void) {
  useEffect(() => {
    const off = Events.On('debug:output', event => {
      const line = typeof event.data === 'string' ? event.data : String(event.data ?? '')
      push(prev => prev + line)
    })
    return () => {
      off()
    }
  }, [push])
}
