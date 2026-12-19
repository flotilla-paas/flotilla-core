"use client";

import { useEffect, useRef, type ButtonHTMLAttributes, type ReactNode } from 'react'

const icons: Record<string, ReactNode> = {
  logo: <><path d="M3 12h18l-3 6H7z" fill="currentColor" stroke="none"/><path d="M4 21c2 0 2.4-1 4-1s2 1 4 1 2.4-1 4-1 2 1 4 1M11 4v5m4-3v3m-8-2v2"/></>,
  box: <><path d="m12 3 8 4.5v9L12 21l-8-4.5v-9zM4 7.5l8 4.5 8-4.5M12 12v9M8 5.25l8 4.5"/></>,
  grid: <><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></>,
  folder: <path d="M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>,
  activity: <path d="M2 12h5l3-7 4 14 3-7h5"/>, 
  plus: <path d="M12 5v14M5 12h14"/>, chevron: <path d="m9 6 6 6-6 6"/>, down: <path d="m6 9 6 6 6-6"/>,
  arrow: <path d="M4 12h15m-6-6 6 6-6 6"/>, external: <path d="M13 5h6v6m0-6-9 9m7-1v5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1h5"/>,
  globe: <><circle cx="12" cy="12" r="9"/><ellipse cx="12" cy="12" rx="4" ry="9"/><path d="M3 12h18"/></>,
  database: <><ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/></>,
  branch: <><circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="6" r="2"/><path d="M6 7v10m12-9c0 5-6 6-12 6"/></>,
  layers: <path d="m12 3 9 5-9 5-9-5zm-9 9 9 5 9-5M3 16l9 5 9-5"/>,
  clock: <><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></>,
  shield: <><path d="M12 3 4 6v6c0 5 8 9 8 9s8-4 8-9V6z"/><path d="m8.5 12 2 2 4.5-4.5"/></>,
  check: <path d="m5 12 4 4L19 6"/>, search: <><circle cx="10.5" cy="10.5" r="5.5"/><path d="m15 15 5 5"/></>,
  more: <><circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/></>,
  settings: <><circle cx="12" cy="12" r="3"/><path d="m10 3-.8 2.5-2 .9L5 5.5 3 9l1.8 1.7v2.6L3 15l2 3.5 2.2-.9 2 .9.8 2.5h4l.8-2.5 2-.9 2.2.9 2-3.5-1.8-1.7v-2.6L21 9l-2-3.5-2.2.9-2-.9L14 3z"/></>,
  x: <path d="m6 6 12 12M18 6 6 18"/>, play: <path d="m8 5 12 7-12 7z"/>, refresh: <path d="M20 8a8 8 0 1 0 0 8m0-13v5h-5"/>,
  terminal: <><rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 8 4 4-4 4m7 0h3"/></>,
  menu: <path d="M4 6h16M4 12h16M4 18h16"/>, alert: <><path d="m12 3 10 17H2z"/><path d="M12 9v4m0 3v.1"/></>,
}
export function Icon({ name, size = 18, className = '' }: { name: string; size?: number; className?: string }) {
  return <svg className={`shrink-0 ${className}`} aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinecap="round" strokeLinejoin="round">{icons[name]}</svg>
}
export const card = 'rounded-xl border border-line bg-white'
export const control = 'min-h-11 w-full rounded-lg border border-[#dcd9e9] bg-white px-3 py-2 text-sm text-ink placeholder:text-muted'
export function Button({ variant = 'default', icon, children, className = '', ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: string; icon?: string }) {
  const themes: Record<string, string> = { default: 'border-line bg-white text-ink hover:bg-[#f3f1fb]', primary: 'border-accent bg-accent text-white hover:bg-[#4730b6]', danger: 'border-[#ad203e] bg-[#ad203e] text-white hover:bg-[#8c1630]', quiet: 'border-transparent text-muted hover:bg-[#f0edf9]' }
  return <button type="button" className={`inline-flex min-h-11 min-w-11 items-center justify-center gap-2 rounded-lg border px-3.5 text-sm font-semibold transition-colors disabled:cursor-not-allowed disabled:bg-[#eeebf5] disabled:text-muted disabled:border-line ${themes[variant]} ${className}`} {...props}>{icon && <Icon name={icon} size={16}/>} {children}</button>
}
export function Badge({ children }: { children: string }) {
  const positive = ['Live', 'Active', 'Succeeded', 'Verified', 'Complete']
  const negative = ['Failed', 'Error', 'Expired', 'Destroying']
  const neutral = ['Inactive', 'Not deployed', 'Cancelled', 'None', 'Revoked', 'Image', 'Git', 'Plain', 'Secret']
  const color = positive.includes(children) ? 'bg-[#e8f7ef] text-[#186241]' : negative.includes(children) ? 'bg-[#fdebf0] text-[#9a2440]' : neutral.includes(children) ? 'bg-[#efedf6] text-[#55516b]' : children === 'Degraded' || children === 'Expiring' ? 'bg-[#fff3dc] text-[#815111]' : 'bg-[#efebff] text-[#5036bb]'
  return <span className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 py-[5px] text-xs font-semibold leading-none ${color}`}><span className="size-1.5 rounded-full bg-current" aria-hidden="true"/>{children}</span>
}
export function Tile({ icon, color = 'purple' }: { icon: string; color?: string }) {
  const colors: Record<string, string> = { purple: 'bg-[#efebff] text-[#6045d0]', blue: 'bg-[#e8f1ff] text-[#305ea4]', green: 'bg-[#e6f6f1] text-[#18725b]', pink: 'bg-[#f9eaf6] text-[#934379]', gray: 'bg-[#f1eef7] text-[#655a84]' }
  return <span className={`inline-flex size-9 shrink-0 items-center justify-center rounded-lg ${colors[color]}`}><Icon name={icon} size={17}/></span>
}
export function Empty({ title, text, action }: { title: string; text: string; action?: ReactNode }) {
  return <div className="grid justify-items-center gap-3 px-5 py-12 text-center"><Tile icon="layers"/><h3 className="font-bold">{title}</h3><p className="max-w-md text-sm text-muted">{text}</p>{action}</div>
}
export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return <label className="grid gap-1.5 text-sm font-semibold">{label}{children}{hint && <span className="font-normal text-muted">{hint}</span>}</label>
}
export function Modal({ title, text, onClose, children }: { title: string; text?: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { const dialog = ref.current; dialog?.showModal(); return () => dialog?.close() }, [])
  return <dialog ref={ref} aria-labelledby="dialog-title" onCancel={e => { e.preventDefault(); onClose() }} className="fixed inset-0 m-auto max-h-[90dvh] w-[min(94vw,560px)] overflow-auto rounded-2xl border border-line bg-white p-0 text-ink shadow-2xl backdrop:bg-[#191533]/55">
    <div className="flex items-start justify-between gap-4 border-b border-line px-6 py-4"><div><h2 id="dialog-title" className="text-xl font-bold">{title}</h2>{text && <p className="mt-1 text-sm text-muted">{text}</p>}</div><Button variant="quiet" icon="x" aria-label="Close dialog" onClick={onClose}/></div>
    <div className="p-6">{children}</div>
  </dialog>
}
export function FleetArt() {
  return <svg aria-hidden="true" viewBox="0 0 410 130" className="pointer-events-none absolute top-0 right-0 hidden h-full w-[42%] lg:block" preserveAspectRatio="xMidYMid slice">
    <defs>
      <pattern id="dots" width="13" height="13" patternUnits="userSpaceOnUse"><circle cx="2" cy="2" r="1" fill="#a99aeb" opacity=".5"/></pattern>
      <linearGradient id="fade"><stop stopColor="white" stopOpacity="0"/><stop offset=".35" stopColor="white"/></linearGradient>
      <mask id="artFade"><rect width="410" height="130" fill="url(#fade)"/></mask>
      <linearGradient id="front" x2="0" y2="1"><stop stopColor="#e8e0ff"/><stop offset="1" stopColor="#c3b3fa"/></linearGradient>
    </defs>
    <g mask="url(#artFade)"><rect width="410" height="130" fill="url(#dots)"/><path d="m56 110 182-94 145 72m-286 38 163-83 144 71M130 130l174-88M199 130l157-81M280 130l98-48" fill="none" stroke="#d4c7fa"/><path d="m106 113 52-27 44 22 33-17m57-28 33-17 34 17 40-21" fill="none" stroke="#9f89eb" strokeDasharray="4 4"/>
    {[[157,60,.74],[286,51,.73],[219,33,1]].map(([x,y,s]) => <g key={x} transform={`translate(${x} ${y}) scale(${s})`} stroke="#8b72de" strokeWidth="1.15" strokeLinejoin="round">
      <path d="m-46 47 54-27 53 27-53 27z" fill="#a68beb" opacity=".20" stroke="none"/><path d="M-43 22 8 -4l50 26v25L8 73l-51-26z" fill="#d9cbfb"/>
      <path d="M8 48 58 22v25L8 73z" fill="#bbabf1"/><path d="M-43 22 8-4l50 26L8 48z" fill="#f2eaff"/><path d="M-43 22 8 48v25l-51-26z" fill="url(#front)"/>
      <path d="m-33 37 16 8m-16-2 16 8m35 0 29-15M18 57l29-15" fill="none"/><circle cx="-5" cy="53" r="2.4" fill="#7154d4" stroke="none"/>
    </g>)}
    <g fill="#9a80e9"><circle cx="106" cy="113" r="3"/><circle cx="360" cy="63" r="3"/><circle cx="398" cy="42" r="3"/></g></g>
  </svg>
}
