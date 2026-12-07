import type { ReactNode } from 'react';

// The products of "Waar jaag jij op?" (Hunts.tsx), drawn in the style of the
// homepage's other drawings (doodles.tsx, the hero): ink lines with round ends
// and one orange part, a little uneven. Each is drawn on a 120×100 grid and
// carries the box around its own lines, so a wide bike and a tall phone can be
// sized by their shape. In the order they ride round.
export type HuntName = 'ps5' | 'omafiets' | 'iphone' | 'bank' | 'headphones' | 'camera' | 'switch' | 'bakfiets' | 'macbook' | 'kitchenaid' | 'watch' | 'dyson';
export interface Hunt { name: HuntName; viewBox: string; lines: ReactNode }
export const hunts: Hunt[] = [
  { name: 'ps5', viewBox: '39 9 78.2 85', lines: <>
    <path d="M53 11c-8 1-12 7-12 15 0 16 4 33 6 48 1 7 3 12 6 16"/>
    <path d="M67 11c8 1 12 7 12 15 0 16-4 33-6 48-1 7-3 12-6 16"/>
    <path d="M53 11h14M53 11v79M67 11v79"/>
    <path d="M45 92h30"/>
    <path className="accent" d="M83 80c1-5 5-8 10-8h10c5 0 9 3 10 8l2 7c1 3-2 5-5 3l-5-4H91l-5 4c-3 2-6 0-5-3z"/>
    <path className="accent" d="M94 78h8"/>
  </> },
  { name: 'omafiets', viewBox: '8 29.8 104 62.3', lines: <>
    <circle cx="28" cy="72" r="18"/><circle cx="92" cy="72" r="18"/>
    <path d="M28 72h28L46 40M28 72l17-30M56 72c5-12 13-24 26-30M82 42l10 30"/>
    <path d="M40 38h13"/>
    <path d="M78 34c4-3 9-3 13 0"/>
    <path className="accent" d="M88 44h18l-3 13H91z"/>
  </> },
  { name: 'iphone', viewBox: '35 6 50 88', lines: <>
    <path d="M45 8h30c5 0 8 3 8 8v68c0 5-3 8-8 8H45c-5 0-8-3-8-8V16c0-5 3-8 8-8z"/>
    <path className="accent" d="M44 15h16c2 0 3 1 3 3v17c0 2-1 3-3 3H44c-2 0-3-1-3-3V18c0-2 1-3 3-3z"/>
    <circle className="accent" cx="47.5" cy="21.5" r="3.4"/><circle className="accent" cx="56.5" cy="26.5" r="3.4"/><circle className="accent" cx="47.5" cy="31.5" r="3.4"/>
  </> },
  { name: 'bank', viewBox: '10 32 100 60', lines: <>
    <path d="M22 54V44c0-6 4-10 10-10h56c6 0 10 4 10 10v10"/>
    <path d="M12 58c0-5 3-8 8-8s8 3 8 8v24H12zM92 58c0-5 3-8 8-8s8 3 8 8v24H92z"/>
    <path d="M28 66h64v16H28z"/>
    <path className="accent" d="M34 40h24c3 0 4 2 4 4v18H34c-2 0-4-2-4-4V44c0-2 2-4 4-4z"/>
    <path d="M17 82v8M103 82v8"/>
  </> },
  { name: 'headphones', viewBox: '22 16 76 70', lines: <>
    <path d="M30 60V52c0-19 13-34 30-34s30 15 30 34v8"/>
    <path d="M32 54h5c3 0 5 2 5 5v20c0 3-2 5-5 5h-5c-5 0-8-4-8-9V63c0-5 3-9 8-9z"/>
    <path d="M88 54h-5c-3 0-5 2-5 5v20c0 3 2 5 5 5h5c5 0 8-4 8-9V63c0-5-3-9-8-9z"/>
    <path className="accent" d="M42 60c3 1 4 4 4 9s-1 8-4 9M78 60c-3 1-4 4-4 9s1 8 4 9"/>
  </> },
  { name: 'camera', viewBox: '10 29 100 59', lines: <>
    <path d="M18 38h84c4 0 6 2 6 6v36c0 4-2 6-6 6H18c-4 0-6-2-6-6V44c0-4 2-6 6-6z"/>
    <path d="M26 38v-7h13v7M83 38v-5h11v5"/>
    <path d="M82 46h15v10H82z"/>
    <circle cx="54" cy="64" r="17"/>
    <circle className="accent" cx="54" cy="64" r="10"/>
  </> },
  { name: 'switch', viewBox: '20 42 80 40', lines: <>
    <path d="M38 44h44v36H38z"/>
    <path className="faint" d="M43 49h34v26H43z"/>
    <path className="accent" d="M38 44h-8c-5 0-8 4-8 9v18c0 5 3 9 8 9h8"/>
    <path d="M82 44h8c5 0 8 4 8 9v18c0 5-3 9-8 9h-8"/>
    <circle className="accent" cx="30" cy="54" r="3"/><circle cx="90" cy="66" r="3"/>
  </> },
  { name: 'bakfiets', viewBox: '6 28 110 66', lines: <>
    <path className="accent" d="M8 46h46v24H8z"/>
    <path className="accent" d="M8 58h46"/>
    <circle cx="24" cy="82" r="10"/><path d="M24 82V70"/>
    <circle cx="98" cy="76" r="16"/>
    <path d="M54 70l16 6h28M70 76l-7-32M98 76L66 50"/>
    <path d="M56 42h14"/>
    <path d="M56 50l5-20M54 30h13"/>
  </> },
  { name: 'macbook', viewBox: '10 24 100 58', lines: <>
    <path d="M30 26h60c3 0 5 2 5 5v41H25V31c0-3 2-5 5-5z"/>
    <path className="faint" d="M31 32h58v34H31z"/>
    <path d="M12 72h96c0 5-3 8-8 8H20c-5 0-8-3-8-8z"/>
    <path className="accent" d="M51 72c1 2 3 3 5 3h8c2 0 4-1 5-3"/>
  </> },
  { name: 'kitchenaid', viewBox: '18 24 81 68', lines: <>
    <path d="M20 90h70"/>
    <path d="M30 90V46c0-12 8-20 20-20h34c8 0 13 5 13 11s-5 11-13 11H46v42"/>
    <path className="accent" d="M50 62h40l-4 20c-1 4-4 6-8 6H62c-4 0-7-2-8-6z"/>
    <path className="accent" d="M47 62h46"/>
    <path d="M70 48v14"/>
    <path className="faint" d="M54 37h22"/>
  </> },
  { name: 'watch', viewBox: '38 8 45 86', lines: <>
    <path d="M50 34l2-24h16l2 24M50 70l2 22h16l2-22"/>
    <circle cx="60" cy="52" r="20"/>
    <path className="accent" d="M60 39a13 13 0 0 1 13 13"/>
    <path d="M60 46v7l5 3"/>
    <path d="M81 46v5M81 56v4"/>
  </> },
  { name: 'dyson', viewBox: '14 10.2 94.2 81.8', lines: <>
    <path d="M16 90h34c2 0 3-1 3-3 0-4-3-7-7-7H24c-5 0-8 4-8 10z"/>
    <path d="M40 80l30-48"/>
    <path className="accent" d="M63 33c-2-3-1-7 2-9l8-5c3-2 7-1 9 2l8 13c2 3 1 7-2 9l-8 5c-3 2-7 1-9-2z"/>
    <path className="accent" d="M70 26l12 19"/>
    <path d="M84 20c3-7 11-10 17-6s7 12 2 17l-8 6"/>
  </> },
];

// The lines twice: first thick and filled in the page's colour, so a symbol in
// front hides the lines of the one behind it, then the drawing itself.
export function HuntSymbol({ hunt }: { hunt: Hunt }) {
  return <svg className="hunt-symbol" viewBox={hunt.viewBox} aria-hidden="true" focusable="false">
    <g className="halo">{hunt.lines}</g><g className="ink">{hunt.lines}</g>
  </svg>;
}
