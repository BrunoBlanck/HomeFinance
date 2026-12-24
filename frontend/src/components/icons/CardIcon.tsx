import type { IconProps } from './types'

/** O cartão visto de frente, com a tarja. Distingue-se do `WalletIcon` pela
 *  silhueta fechada, sem aba (docs/DESIGN.md, spec 0011 (a)). */
export function CardIcon({ size = 20, title }: IconProps) {
  return (
    // biome-ignore lint/a11y/noSvgWithoutTitle: sem `title` o icone e decorativo e sai com aria-hidden; o contrato esta em icons/types.ts
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      role={title ? 'img' : undefined}
      aria-hidden={title ? undefined : true}
      focusable="false"
    >
      {title ? <title>{title}</title> : null}
      <rect x="3.75" y="5.75" width="16.5" height="12.5" rx="1.5" />
      <path d="M3.75 9.75h16.5" />
      <path d="M7.25 14.25h3.5" />
    </svg>
  )
}
