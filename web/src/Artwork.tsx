import { useId } from 'react'

/* The onboarding graphic and deployment controls share the same isometric hardware. */
function Plate({ y = 0, color = 'pale' }: { y?: number, color?: 'pale' | 'indigo' | 'dark' }) {
  const [top, left, right, line] = {
    pale: ['#fff', '#e3e3ff', '#c5c5f5', '#b0afe6'],
    indigo: ['#7468ff', '#5347de', '#4539c1', '#8074ed'],
    dark: ['#423f67', '#2a2946', '#1f1f37', '#514e79'],
  }[color]
  return <g transform={'translate(0 ' + y + ')'} stroke={line} strokeLinejoin="round" strokeWidth="1">
    <path fill={left} d="M-70 0h70v58q-4 0-8-2l-57-32q-5-3-5-8Z"/>
    <path fill={right} d="M70 0H0v58q4 0 8-2l57-32q5-3 5-8Z"/>
    <path fill={top} d="M-65-7l57-32q8-4 16 0L65-7q10 7 0 14L8 39q-8 4-16 0L-65 7q-10-7 0-14Z"/>
    <path stroke={color === 'pale' ? '#573fe6' : '#83e2c4'} strokeWidth="4" strokeLinecap="round" d="m-57 19 1 .6m7 4 1 .6m7 4 1 .6"/>
    <path stroke={color === 'pale' ? '#aba8e5' : '#8580e8'} strokeLinecap="round" strokeWidth="2.7" d="m60 18-17 10"/>
  </g>
}

function Node({ type }: { type: 'server' | 'file' | 'terminal' | 'relay' }) {
  return <g>
    <path d="M-80 18-6-22Q0-26 6-22L80 18Q90 24 80 30L6 72Q0 76-6 72L-80 30Q-90 24-80 18Z" fill="#7d76ef" opacity=".16"/>
    {type === 'server' && <>
      <Plate y={4} color="dark"/><Plate y={-21} color="dark"/><Plate y={-46} />
      <g transform="matrix(.9 .5 -.9 .5 0 -46)" fill="none" stroke="#8682cb" strokeWidth="3" strokeLinecap="round">
        <path d="M-18-12H18M-18 0H18M-18 12H18"/>
      </g>
    </>}
    {type === 'terminal' && <>
      <Plate color="dark" />
      <path stroke="#b4f4ce" strokeWidth="7" strokeLinecap="round" strokeLinejoin="round" fill="none" d="M-12-18V-4H-37M-14 6l20 11"/>
    </>}
    {type === 'file' && <>
      <Plate color="pale"/>
      <g transform="matrix(1 -.5 0 1 0 0)">
        <path d="M-33-72h47l21 21v66h-68Z" fill="#b0aeff" stroke="#847deb" strokeWidth="2" strokeLinejoin="round"/>
        <path d="M-24-63h47l21 21v66h-68Z" fill="#fcfbff" stroke="#847deb" strokeWidth="2" strokeLinejoin="round"/>
        <path d="M23-63v21h21" fill="#ccc7ff" stroke="#847deb" strokeWidth="2" strokeLinejoin="round"/>
        <path stroke="#6055e8" strokeWidth="4" strokeLinecap="round" fill="none" d="M2-30q-9 0-9 8v6q0 4-6 5 6 1 6 5v6q0 8 9 8m16-38q9 0 9 8v6q0 4 6 5-6 1-6 5v6q0 8-9 8"/>
      </g>
    </>}
    {type === 'relay' && <>
      <Plate y={4} color="pale"/>
      <Plate y={-19} color="pale"/>
      <g className="float-layer">
        <Plate y={-53} color="indigo"/>
        <g transform="matrix(2 1.12 -2 1.12 0 -53) translate(-20 -20)">
          <path fill="#b4f4ce" d="M11 10h18l-5.5 6H5.5Z"/>
          <path fill="#fff" d="M16 18h18.5l-6 6H22l6 7h-8l-6-7H9.8Z"/>
        </g>
      </g>
    </>}
  </g>
}

export function MiniNode({ type }: { type: 'server' | 'file' }) {
  return <svg className="mini-node" aria-hidden="true" viewBox="-90 -96 180 180"><Node type={type} /></svg>
}

export function Artwork() {
  const id = useId()
  const paths = [
    'M110 224V190Q110 181 122 174L254 99',
    'M450 224V190Q450 181 438 174L306 99',
    'M110 225 264 312Q280 321 296 312L450 225',
    'M280 133V304',
  ]
  return <svg className="artwork" viewBox="0 0 560 401" role="img" aria-label="Relay 将配置文件通过 SSH 传送到服务器">
    <defs>
      <pattern id={id} width="32" height="18" patternUnits="userSpaceOnUse">
        <path d="M0 0 32 18M32 0 0 18" fill="none" stroke="#d6d7f5" strokeWidth=".65"/>
        <circle cx="16" cy="9" r="1" fill="#c0c1ef"/>
      </pattern>
    </defs>
    <path fill={'url(#' + id + ')'} d="M-10 210 275 46 570 210 272 386Z"/>
    <g fill="none" stroke="#b9b8f4" strokeWidth="1.25">
      <path strokeDasharray="4 6" d="M280 10V83 M-20 123 280 293 580 123 M-20 300 200 179 M580 300 360 179"/>
      {[[28,156],[166,76],[388,76],[530,156],[47,310],[513,310],[194,338],[366,338]].map(([x,y]) =>
        <path key={x} transform={'translate(' + x + ' ' + y + ')'} d="M-5 0H5M0-5V5"/>)}
    </g>
    {paths.map((path, i) => <g key={path}>
      <path d={path} fill="none" stroke="#d1ceff" strokeWidth="7"/>
      <path d={path} fill="none" stroke="#8177f4" strokeWidth="1.5"/>
      <circle r="4.5" fill="#574aec" stroke="white" strokeWidth="2.5">
        <animateMotion dur={3.7+i*.6 + 's'} repeatCount="indefinite" path={path}/>
      </circle>
    </g>)}
    <g transform="translate(110 223) scale(.92)"><Node type="server"/></g>
    <g transform="translate(450 223) scale(.92)"><Node type="file"/></g>
    <g transform="translate(280 125) scale(1.2)"><Node type="relay"/></g>
    <g transform="translate(280 306) scale(.72)"><Node type="terminal"/></g>
    <g fill="#655f9a" textAnchor="middle" fontSize="12" letterSpacing="1.8" fontFamily="Consolas,monospace">
      <text x="110" y="312">SSH</text>
      <text x="450" y="312">CONFIG</text>
      <text x="280" y="386">AGENT</text>
    </g>
  </svg>
}
