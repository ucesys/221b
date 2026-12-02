/**
 * A heading's text where the heading is shown in capitals: vCPU stays as it
 * is written, since VCPU is no word (owner-42).
 */
export function Caps({ text }: { text: string }) {
  if (!text.includes('vCPU')) return text
  return text.split(/(vCPU)/).map((part, i) =>
    i % 2 ? (
      <span key={i} style={{ textTransform: 'none' }}>
        {part}
      </span>
    ) : (
      part
    ),
  )
}
