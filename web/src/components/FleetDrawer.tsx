import { useEffect, useState, type ReactNode, type Ref, type RefObject } from 'react'
import { copyText } from '../lib/clipboard'
import { COLOR_NAMES, LABEL_KEY_RE, LABEL_VAL_RE, splitLabel } from '../lib/fleets'
import { CheckIcon, CloseIcon, CopyIcon } from './Icons'

/**
 * The drawer of a fleet (owner-20): the fleet editor's, and the picked
 * nodes' into a new fleet, into one or out of one, so they look alike. A
 * header with the kind line, the name as title and close; a body on the
 * page's background; a footer with the buttons, the main one first.
 */
export function FleetDrawer({
  kindLine,
  title,
  label,
  testId,
  mode,
  closeLabel,
  closeRef,
  zIndex = 40,
  tools,
  footer,
  onClose,
  children,
}: {
  kindLine: string
  title: string
  /** The dialog's name for screen readers. */
  label: string
  testId: string
  mode?: string
  closeLabel: string
  closeRef?: Ref<HTMLButtonElement>
  zIndex?: number
  /** Beside the close button: the fleet's Tools. */
  tools?: ReactNode
  footer: ReactNode
  onClose: () => void
  children: ReactNode
}) {
  return (
    <div style={{ position: 'fixed', top: 0, right: 0, bottom: 0, left: 0, zIndex, display: 'flex', justifyContent: 'flex-end' }}>
      <button aria-label={closeLabel} tabIndex={-1} onClick={onClose} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0, padding: 0, background: 'var(--backdrop)', cursor: 'default' }} />
      <aside
        className="rk-drawer"
        role="dialog"
        aria-modal="true"
        aria-label={label}
        data-testid={testId}
        data-mode={mode}
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            e.stopPropagation()
            onClose()
          }
        }}
        style={{ position: 'relative', width: 'min(700px, 100%)', height: '100%', display: 'flex', flexDirection: 'column', background: 'var(--surface)', borderLeft: '1px solid var(--line)', boxShadow: 'var(--shadow)' }}
      >
        <div style={{ flex: 'none', padding: '16px 20px 14px', display: 'flex', alignItems: 'flex-start', gap: 10, borderBottom: '1px solid var(--line)' }} data-testid="fleet-drawer-head">
          <div style={{ flex: '1 1 auto', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>{kindLine}</span>
            <h2 style={{ margin: 0, fontSize: 17, fontWeight: 600, lineHeight: 1.3, overflowWrap: 'anywhere' }}>{title}</h2>
          </div>
          {tools}
          <button ref={closeRef} className="rk-icon-btn" aria-label={closeLabel} title="Close (Esc)" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <div style={{ flex: '1 1 auto', minHeight: 0, overflow: 'auto', padding: '18px 20px 28px', display: 'flex', flexDirection: 'column', gap: 20, background: 'var(--bg)' }}>{children}</div>
        <div
          style={{ flex: 'none', display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, padding: '12px calc(20px + var(--fab-space, 0px)) 12px 20px', borderTop: '1px solid var(--line)', background: 'var(--surface)' }}
          data-testid="fleet-drawer-foot"
        >
          {footer}
        </div>
      </aside>
    </div>
  )
}

/** Why a deploy label will not do, or "" (R2-11). */
export function deployProblem(deploy: string): string {
  const dep = deploy.trim()
  if (!dep) return ''
  const [dk, dv] = splitLabel(dep)
  return !dep.includes('=') || !LABEL_KEY_RE.test(dk) || !dv || !LABEL_VAL_RE.test(dv) ? 'The deploy label is key=value: a node label with a value, such as fleet=edge.' : ''
}

const fieldStyle = { display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)' } as const

/**
 * A fleet's own fields, the same in every fleet drawer (owner-20): Name,
 * Description, Deploy label (with Use <label> where one is offered) and
 * Colour; the editor adds how nodes join after them.
 */
export function FleetFields({
  testPrefix,
  name,
  onName,
  nameRef,
  namePlaceholder = 'For example: GPU workers',
  desc,
  onDesc,
  deploy,
  onDeploy,
  deployUse,
  color,
  onColor,
  children,
}: {
  /** "fleet" in the editor: fleet-name, fleet-desc, fleet-deploy. */
  testPrefix: string
  name: string
  onName: (v: string) => void
  nameRef?: RefObject<HTMLInputElement | null>
  namePlaceholder?: string
  desc: string
  onDesc: (v: string) => void
  deploy: string
  onDeploy: (v: string) => void
  /** A label of the fleet the deploy label can be. */
  deployUse?: string
  color: number
  onColor: (c: number) => void
  children?: ReactNode
}) {
  return (
    <section className="rk-card" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 12 }}>
      <label style={fieldStyle}>
        Name
        <span className="rk-field">
          <input ref={nameRef} type="text" value={name} onChange={(e) => onName(e.target.value)} placeholder={namePlaceholder} data-testid={`${testPrefix}-name`} />
        </span>
      </label>
      <label style={fieldStyle}>
        Description
        <span className="rk-field">
          <input type="text" value={desc} onChange={(e) => onDesc(e.target.value)} placeholder="What runs on these nodes (optional)" data-testid={`${testPrefix}-desc`} />
        </span>
      </label>
      <label style={fieldStyle}>
        <span>
          Deploy label{' '}
          <span style={{ fontWeight: 400 }}>
            — the node label that pins Helm applications to this fleet.
            {deployUse && !deploy.trim() ? (
              <>
                {' '}
                <button type="button" className="rk-link" onClick={() => onDeploy(deployUse)} data-testid={`${testPrefix}-deploy-use`}>
                  Use {deployUse}
                </button>
              </>
            ) : null}
          </span>
        </span>
        <span className="rk-field">
          <input type="text" className="rk-mono" value={deploy} onChange={(e) => onDeploy(e.target.value)} placeholder="fleet=edge (optional)" spellCheck={false} data-testid={`${testPrefix}-deploy`} />
        </span>
      </label>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8 }}>
        <span style={{ fontSize: 12, color: 'var(--fg3)', marginRight: 4 }}>Color</span>
        <div role="radiogroup" aria-label="Color" style={{ display: 'flex', gap: 8 }} data-testid={`${testPrefix}-color`}>
          {COLOR_NAMES.map((c, i) => (
            <button key={c} className="rk-swatch" role="radio" aria-checked={color === i} aria-label={c} data-c={i} onClick={() => onColor(i)} />
          ))}
        </div>
      </div>
      {children}
    </section>
  )
}

/**
 * Commands to run, with a small copy icon in the box's top right corner
 * (owner-21), as the other code boxes of 221B have it: "Copy the
 * commands", and "Copied" for a moment after a click.
 */
export function CommandBox({ commands, testId }: { commands: string[]; testId: string }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const t = window.setTimeout(() => setCopied(false), 1500)
    return () => window.clearTimeout(t)
  }, [copied])
  const label = copied ? 'Copied' : 'Copy the commands'
  return (
    <div style={{ position: 'relative' }}>
      <pre
        className="rk-mono"
        data-testid={testId}
        style={{ margin: 0, padding: '10px 40px 10px 12px', fontSize: 12, background: 'var(--surface2)', border: '1px solid var(--line)', borderRadius: 8, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}
      >
        {commands.join('\n')}
      </pre>
      <button
        type="button"
        className="rk-icon-btn"
        aria-label={label}
        title={label}
        style={{ position: 'absolute', top: 4, right: 4 }}
        onClick={() => void copyText(commands.join('\n')).then((ok) => ok && setCopied(true))}
        data-copied={copied || undefined}
        data-testid={`${testId}-copy`}
      >
        {copied ? <CheckIcon /> : <CopyIcon />}
      </button>
    </div>
  )
}
