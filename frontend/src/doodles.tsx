import type { ReactNode } from 'react';

// Small line drawings for the homepage, in the hero drawing's ink with orange
// accents. Lines are a little uneven on purpose, so they read as drawn.
export type DoodleName = 'photos' | 'account' | 'parcel' | 'far' | 'link' | 'tag' | 'pin' | 'plane';
const picture = (inner: ReactNode) => <>
  <path d="M6 10c1-2 3-3 5-3h26c2 0 4 1 4 3v20c0 2-2 4-4 4H11c-2 0-4-2-5-4z" />
  <path d="M9 30l9-10 7 6 5-4 9 8" /><circle cx="31" cy="15" r="3" />{inner}
</>;
const drawings: Record<DoodleName, ReactNode> = {
  photos: <>
    <g transform="rotate(-7 26 30)">{picture(null)}</g>
    <g className="accent" transform="translate(62 38) rotate(6 26 30)">{picture(null)}</g>
    <path className="faint" d="M54 52c3-3 6-4 9-3" />
  </>,
  account: <>
    <path d="M37 36c0-8 6-14 13-14s13 6 13 14-6 14-13 14-13-6-13-14z" />
    <path d="M24 88c2-17 12-27 26-27s24 10 26 27" />
    <path className="accent" d="M90 16l4 8 9 1-7 6 2 9-8-5-8 5 2-9-7-6 9-1z" />
    <path d="M90 57c-4 0-6 4-6 10s2 10 6 10 6-4 6-10-2-10-6-10z" />
  </>,
  parcel: <>
    <path d="M18 44l34-15 36 15v36l-36 15-34-15z M18 44l34 15 36-15 M52 59v36" />
    <path className="accent" d="M35 37l36 15v12" />
    <path className="accent" d="M94 28c6-2 12-2 18 0 M104 21l8 7-8 7" />
  </>,
  far: <>
    <path d="M14 76V61l11-9 11 9v15z M22 76v-8h6v8" />
    <path className="faint dotted" d="M40 70c14-10 26 4 40-6s12-22 18-28" />
    <path className="accent" d="M98 9c-7 0-11 5-11 11 0 8 11 19 11 19s11-11 11-19c0-6-4-11-11-11z M98 17c2 0 3 1 3 3s-1 3-3 3-3-1-3-3 1-3 3-3z" />
    <path className="faint" d="M84 52c8 4 18 4 26 0 M80 92c10-3 22-3 32 0" />
  </>,
  link: <>
    <path d="M28 72l14-14c5-5 13-5 18 0s5 13 0 18l-7 7c-5 5-13 5-18 0" />
    <path d="M86 32L72 46c-5 5-13 5-18 0s-5-13 0-18l7-7c5-5 13-5 18 0" />
    <path className="accent" d="M100 70c-2-3-5-4-8-4-6 0-10 5-10 11s4 11 10 11c3 0 6-1 8-4 M77 74h14 M77 80h12" />
  </>,
  tag: <>
    <path d="M30 26h34l30 31-34 34-30-31z" />
    <path d="M40 38c0-3 2-5 5-5s5 2 5 5-2 5-5 5-5-2-5-5z M42 33c-6-13-19-17-29-11" />
    <path className="accent" d="M66 60c-2-2-4-3-6-3-4 0-7 3-7 8s3 8 7 8c2 0 4-1 6-3 M50 63h10 M50 68h9" />
    <path className="accent" d="M102 18v12 M96 24h12 M108 44v6 M105 47h6" />
  </>,
  // The cards of Product toevoegen: where, how often, and the Telegram message.
  pin: <>
    <path d="M60 88C47 71 36 58 37 43c1-14 11-24 24-24 13 1 23 11 22 25-1 13-10 26-23 44z" />
    <path className="accent" d="M60 33c6 0 10 4 10 10s-4 10-10 10-10-4-10-10 4-10 10-10z" />
    <path className="faint" d="M40 93c13-3 27-3 40 0" />
  </>,
  plane: <>
    <path d="M17 51l84-34-15 67-26-18-12 14 1-21 33-29-42 25z" />
    <path className="accent" d="M48 60l12 7" />
    <path className="faint" d="M12 74c8 2 15 0 21-6" />
  </>,
};
export function Doodle({ name, className }: { name: DoodleName; className?: string }) {
  return <svg className={'doodle' + (className ? ' ' + className : '')} viewBox="0 0 120 100" fill="none" aria-hidden="true">{drawings[name]}</svg>;
}

