// Homepage background: a line drawing of a typical Marktplaats find that faces
// the visitor, then turns once and redraws itself into the next one (omafiets,
// game console, sofa). Every drawing is a set of 3D polylines resampled to the
// same length, so any line can morph into its partner in the next drawing.

type Point = [number, number, number];
interface Line { pts: Point[]; accent: boolean }

const POINTS = 28, DISTANCE = 6, PITCH = -.08, FADE = .4;
const HOLD = 3.2, CHANGE = 3, SWAY = .5, LIFT = .07; // seconds facing the visitor, seconds turning into the next find
const STAGGER = .6, TRAIL = .12, SWIRL = .25, BULGE = .06; // how the lines travel during a change
const INK = [25, 25, 25], ORANGE = [239, 91, 36]; // the Lookout logo's ink and orange

const lerp = (a: number, b: number, t: number) => a + (b - a) * t;
const ease = (t: number) => t < .5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2;

function resample(pts: Point[]): Point[] {
  const length = [0];
  for (let i = 1; i < pts.length; i++) length.push(length[i - 1] + Math.hypot(pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1], pts[i][2] - pts[i - 1][2]));
  const total = length[length.length - 1];
  return Array.from({ length: POINTS }, (_, k) => {
    const at = total * k / (POINTS - 1);
    let i = 1;
    while (i < length.length - 1 && length[i] < at) i++;
    const s = length[i] - length[i - 1] ? (at - length[i - 1]) / (length[i] - length[i - 1]) : 0;
    return [lerp(pts[i - 1][0], pts[i][0], s), lerp(pts[i - 1][1], pts[i][1], s), lerp(pts[i - 1][2], pts[i][2], s)];
  });
}

function drawing() {
  const lines: Line[] = [];
  const add = (pts: Point[], accent = false) => { lines.push({ pts: resample(pts), accent }); };
  const seg = (a: Point, b: Point, accent = false) => add([a, b], accent);
  const ring = (c: Point, r: number, axis: 'x' | 'y' | 'z', accent = false, from = 0, to = Math.PI * 2, n = 44) => add(Array.from({ length: n + 1 }, (_, i): Point => {
    const a = from + (to - from) * i / n, u = Math.cos(a) * r, v = Math.sin(a) * r;
    return axis === 'z' ? [c[0] + u, c[1] + v, c[2]] : axis === 'y' ? [c[0] + u, c[1], c[2] + v] : [c[0], c[1] + v, c[2] + u];
  }), accent);
  const curve = (p0: Point, p1: Point, p2: Point, p3: Point, accent = false) => add(Array.from({ length: 21 }, (_, i): Point => {
    const t = i / 20, m = 1 - t;
    return [0, 1, 2].map(j => m * m * m * p0[j] + 3 * m * m * t * p1[j] + 3 * m * t * t * p2[j] + t * t * t * p3[j]) as Point;
  }), accent);
  const box = (x0: number, x1: number, y0: number, y1: number, z0: number, z1: number, accent = false, hatch: { top?: number; front?: number; side?: number } = {}) => {
    const c: Point[] = [[x0, y0, z0], [x1, y0, z0], [x1, y1, z0], [x0, y1, z0], [x0, y0, z1], [x1, y0, z1], [x1, y1, z1], [x0, y1, z1]];
    for (const [a, b] of [[0, 1], [1, 2], [2, 3], [3, 0], [4, 5], [5, 6], [6, 7], [7, 4], [0, 4], [1, 5], [2, 6], [3, 7]]) seg(c[a], c[b], accent);
    for (let i = 1; i < (hatch.top ?? 0); i++) { const z = lerp(z0, z1, i / hatch.top!); seg([x0, y1, z], [x1, y1, z], accent); }
    for (let i = 1; i < (hatch.front ?? 0); i++) { const y = lerp(y0, y1, i / hatch.front!); seg([x0, y, z1], [x1, y, z1], accent); }
    for (let i = 1; i < (hatch.side ?? 0); i++) { const y = lerp(y0, y1, i / hatch.side!); seg([x1, y, z0], [x1, y, z1], accent); seg([x0, y, z0], [x0, y, z1], accent); }
  };
  // A cushion: a box with rounded top edges.
  const cushion = (x0: number, x1: number, y0: number, y1: number, z0: number, z1: number, accent = false) => {
    const r = Math.min(y1 - y0, z1 - z0) * .35;
    const corner = (x: number, z: number, start: number): Point[] => Array.from({ length: 9 }, (_, i) => { const a = start - i / 8 * Math.PI / 2; return [x, y1 - r + Math.sin(a) * r, z + Math.cos(a) * r]; });
    for (const x of [x0, x1]) add([[x, y0, z0], [x, y1 - r, z0], ...corner(x, z0 + r, Math.PI), ...corner(x, z1 - r, Math.PI / 2), [x, y0, z1]], accent);
    for (const [y, z] of [[y0, z0], [y0, z1], [y1, z0 + r], [y1, z1 - r], [y1 - r, z0], [y1 - r, z1]]) seg([x0, y, z], [x1, y, z], accent);
  };
  return { lines, add, seg, ring, curve, box, cushion };
}

// Scales a drawing and stands it with its lowest point at height floor. The
// search bar covers the lower part of the bike's wheels, so shorter finds are
// raised to stand just above it and stay readable.
function placed(lines: Line[], size: number, floor: number): Line[] {
  const low = Math.min(...lines.flatMap(line => line.pts.map(p => p[1])));
  return lines.map(line => ({ ...line, pts: line.pts.map(([x, y, z]): Point => [x * size, (y - low) * size + floor, z * size]) }));
}

// Omafiets, side-on in the XY plane with its width along Z.
function bike() {
  const d = drawing(), rear: Point = [-.62, -.3, 0], front: Point = [.62, -.3, 0], crank: Point = [.02, -.32, 0], seat: Point = [-.16, .3, 0], headTop: Point = [.44, .34, 0], headBottom: Point = [.48, .17, 0];
  for (const c of [rear, front]) {
    d.ring([c[0], c[1], .03], .42, 'z'); d.ring([c[0], c[1], -.03], .42, 'z'); d.ring(c, .46, 'z');
    for (let i = 0; i < 18; i++) { const a = i / 18 * Math.PI * 2; d.seg([c[0], c[1], i % 2 ? .04 : -.04], [c[0] + Math.cos(a) * .41, c[1] + Math.sin(a) * .41, 0]); }
    d.ring(c, .5, 'z', false, Math.PI * .1, Math.PI * .95, 24); // mudguard
  }
  d.seg(crank, seat);
  for (const z of [.04, -.04]) d.seg([seat[0], seat[1], z], [rear[0], rear[1], z]);
  for (const z of [.05, -.05]) d.seg([crank[0], crank[1], z], [rear[0], rear[1], z]);
  d.curve(headBottom, [.36, -.05, 0], [.18, -.3, 0], crank); d.curve([.46, .25, 0], [.3, .02, 0], [.12, -.2, 0], [-.02, -.24, 0]); // step-through tubes
  d.seg(headTop, headBottom);
  for (const z of [.05, -.05]) d.seg([headBottom[0], headBottom[1], z], [front[0], front[1], z]);
  d.seg(headTop, [.4, .52, 0]); d.curve([.28, .5, -.3], [.4, .56, -.2], [.4, .56, .2], [.28, .5, .3]); // stem and swept-back bars
  d.ring([seat[0] - .02, seat[1] + .06, 0], .09, 'y'); d.ring([seat[0] - .02, seat[1] + .08, 0], .06, 'y'); // saddle
  d.box(-.86, -.2, .18, .2, -.1, .1, false, { top: 5 }); // rack
  d.box(.58, .9, .32, .54, -.15, .15, true, { front: 4, side: 4 }); // basket
  d.ring(crank, .1, 'z'); d.seg([crank[0], crank[1], .14], [crank[0] + .12, crank[1] - .14, .14]); d.seg([crank[0], crank[1], -.14], [crank[0] - .12, crank[1] + .14, -.14]);
  d.curve([crank[0], crank[1] + .08, .07], [-.2, -.16, .07], [-.45, -.2, .07], [rear[0], rear[1] + .06, .07]); // chain guard
  return d.lines;
}

// A slab game console with its controller leaning against the front, face
// turned to the visitor so it reads as a console even seen straight on.
function gameConsole() {
  const d = drawing(), pad = drawing();
  d.box(-.8, .8, -.4, -.02, -.55, .4, false, { top: 11, side: 5 }); d.box(-.84, .84, -.46, -.4, -.59, .44);
  d.seg([-.68, -.17, .4], [-.12, -.17, .4]); d.seg([-.68, -.23, .4], [-.12, -.23, .4]); d.ring([-.72, -.09, .4], .03, 'z', true); // disc slot, power light
  const outline = Array.from({ length: 65 }, (_, i): Point => {
    const a = i / 64 * Math.PI * 2, x = Math.cos(a) * .44, grip = Math.abs(x) > .2 && Math.sin(a) > 0 ? .14 * (Math.abs(x) - .2) / .24 : 0;
    return [x, 0, Math.sin(a) * .17 + grip];
  });
  pad.add(outline, true); pad.add(outline.map(([x, y, z]): Point => [x, y + .08, z]), true);
  pad.ring([-.1, .09, .05], .06, 'y', true); pad.ring([.14, .09, .05], .06, 'y', true); // sticks
  pad.seg([-.33, .09, -.02], [-.21, .09, -.02], true); pad.seg([-.27, .09, -.08], [-.27, .09, .04], true); // d-pad
  for (const [x, z] of [[.3, -.06], [.36, 0], [.3, .06], [.24, 0]]) pad.ring([x, .09, z], .022, 'y', true, 0, Math.PI * 2, 10);
  const lean = 1.19, size = .85, cos = Math.cos(lean), sin = Math.sin(lean);
  const stand = ([x, y, z]: Point): Point => [.3 + x * size, -.21 + (y * cos - z * sin) * size, .58 + (y * sin + z * cos) * size];
  for (const line of pad.lines) d.lines.push({ ...line, pts: line.pts.map(stand) });
  d.curve(stand([.3, .04, -.12]), [.62, -.04, .52], [.74, -.18, .5], [.74, -.33, .4]); // cable into the front port
  return d.lines;
}

// A three-seat sofa with one orange cushion.
function sofa() {
  const d = drawing();
  d.box(-.9, .9, -.4, -.16, -.38, .36, false, { front: 3 });
  for (const [x0, x1] of [[-.88, -.3], [-.29, .29], [.3, .88]]) d.cushion(x0, x1, -.16, 0, -.18, .36);
  d.box(-.9, .9, -.16, .5, -.38, -.2);
  for (const [x0, x1] of [[-.86, -.31], [-.28, .28], [.31, .86]]) d.cushion(x0, x1, 0, .44, -.22, -.06);
  for (const x of [-1.08, .9]) { d.box(x, x + .18, -.4, .12, -.4, .38, false, { side: 4 }); d.ring([x + .09, .12, -.01], .09, 'x', false, 0, Math.PI, 12); }
  for (const [x, z] of [[-1.02, -.34], [1.02, -.34], [-1.02, .32], [1.02, .32]]) d.seg([x, -.4, z], [x, -.52, z]);
  d.cushion(-.74, -.42, .02, .3, -.06, .06, true);
  return d.lines;
}

// The minimum-cost assignment (Hungarian method) of rows to columns, with no
// more rows than columns. Returns the column picked for each row.
function assign(cost: number[][]): number[] {
  const n = cost.length, m = cost[0].length, u = new Float64Array(n + 1), v = new Float64Array(m + 1), owner = new Int32Array(m + 1), way = new Int32Array(m + 1);
  for (let i = 1; i <= n; i++) {
    owner[0] = i;
    let j0 = 0;
    const least = new Float64Array(m + 1).fill(Infinity), used = new Uint8Array(m + 1);
    do {
      used[j0] = 1;
      const i0 = owner[j0];
      let delta = Infinity, j1 = 0;
      for (let j = 1; j <= m; j++) {
        if (used[j]) continue;
        const reduced = cost[i0 - 1][j - 1] - u[i0] - v[j];
        if (reduced < least[j]) { least[j] = reduced; way[j] = j0; }
        if (least[j] < delta) { delta = least[j]; j1 = j; }
      }
      for (let j = 0; j <= m; j++) if (used[j]) { u[owner[j]] += delta; v[j] -= delta; } else least[j] -= delta;
      j0 = j1;
    } while (owner[j0]);
    do { const j1 = way[j0]; owner[j0] = owner[j1]; j0 = j1; } while (j0);
  }
  const column = new Array<number>(n);
  for (let j = 1; j <= m; j++) if (owner[j]) column[owner[j] - 1] = j - 1;
  return column;
}

// How far line b is from line a, running b whichever way round is shorter.
const gap = (a: Point[], b: Point[], reversed: boolean) => {
  let sum = 0;
  for (let k = 0; k < POINTS; k++) { const q = b[reversed ? POINTS - 1 - k : k]; sum += (a[k][0] - q[0]) ** 2 + (a[k][1] - q[1]) ** 2 + (a[k][2] - q[2]) ** 2; }
  return sum;
};
const apart = (a: Point[], b: Point[]) => Math.min(gap(a, b, false), gap(a, b, true));
const facing = (a: Point[], b: Point[]) => gap(a, b, true) < gap(a, b, false) ? [...b].reverse() : b;

// Where a drawing stands: its floor height and half its width and depth.
function footprint(lines: Line[]) {
  const all = lines.flatMap(line => line.pts), span = (j: number) => (Math.max(...all.map(p => p[j])) - Math.min(...all.map(p => p[j]))) / 2;
  return { floor: Math.min(...all.map(p => p[1])), wide: span(0), deep: span(2) };
}

interface Strand { a: Point[]; b: Point[]; accentA: number; accentB: number; inkA: number; inkB: number; delay: number }
interface Change { strands: Strand[]; from: ReturnType<typeof footprint>; to: ReturnType<typeof footprint> }

// Pair every line of one drawing with the closest line of the next, so each
// line only travels a short way. Lines left over split off from (or melt into)
// their nearest line and fade in (or out) as they go, so nothing is drawn twice.
function change(from: Line[], to: Line[]): Change {
  const merging = from.length > to.length, few = merging ? to : from, many = merging ? from : to;
  const cost = few.map(f => many.map(m => apart(f.pts, m.pts)));
  const column = assign(cost), own = new Map(column.map((j, i) => [j, i]));
  const strands = many.map((line, j): Strand => {
    const i = own.get(j) ?? cost.reduce((best, row, r) => row[j] < cost[best][j] ? r : best, 0), extra = !own.has(j);
    const [a, b] = merging ? [line, few[i]] : [few[i], line];
    const high = (a.pts.reduce((sum, p) => sum + p[1], 0) + b.pts.reduce((sum, p) => sum + p[1], 0)) / (2 * POINTS);
    return {
      a: a.pts, b: facing(a.pts, b.pts), accentA: +a.accent, accentB: +b.accent,
      inkA: extra && !merging ? 0 : 1, inkB: extra && merging ? 0 : 1,
      // Rebuilt from the floor up, with a little jitter so it doesn't look mechanical.
      delay: Math.min(1, Math.max(0, (high + .6) / 1.3 + .06 * Math.sin(j * 12.9898))),
    };
  });
  return { strands, from: footprint(from), to: footprint(to) };
}

let finds: Line[][] | null = null;
const changes: Change[] = [];

export function drawLineArt(ctx: CanvasRenderingContext2D, width: number, height: number, seconds: number) {
  finds ??= [bike(), placed(gameConsole(), 1.2, -.36), placed(sofa(), 1, -.38)];
  const cx = width / 2, cy = height * .52, scale = Math.min(height * .36, width * .3);
  const cycle = HOLD + CHANGE, step = Math.floor(seconds / cycle), local = seconds - step * cycle, at = step % finds.length;
  const { strands, from, to } = changes[at] ??= change(finds[at], finds[(at + 1) % finds.length]);
  // While it holds it faces the visitor and sways a little, winding back just
  // before it goes. Then it lifts, makes one full turn and redraws itself into
  // the next find while its back is turned, landing face-on again.
  let yaw = 0, morph = 0, lift = 0;
  if (local < HOLD) { const u = local / HOLD; yaw = SWAY * Math.sin(2 * Math.PI * u) * Math.sin(Math.PI * u); } else {
    const v = (local - HOLD) / CHANGE;
    yaw = Math.PI * (1 - Math.cos(Math.PI * v));
    morph = Math.min(1, Math.max(0, (v - .1) / .8));
    lift = LIFT * Math.sin(Math.PI * v) ** 2;
  }
  const cosYaw = Math.cos(yaw), sinYaw = Math.sin(yaw), cosPitch = Math.cos(PITCH), sinPitch = Math.sin(PITCH), weight = Math.max(1, scale / 260);
  const settled = ease(morph), floor = lerp(from.floor, to.floor, settled);
  ctx.clearRect(0, 0, width, height);
  ctx.lineCap = 'round';
  // Engraved floor shadow: as wide as the turning drawing, shrinking and paling
  // while it is off the ground.
  const halfWide = lerp(Math.abs(from.wide * cosYaw) + Math.abs(from.deep * sinYaw), Math.abs(to.wide * cosYaw) + Math.abs(to.deep * sinYaw), settled);
  const shadowY = cy - (floor - .06) * scale, airborne = lift / LIFT;
  ctx.strokeStyle = `rgba(${INK},${.16 * FADE * (1 - .55 * airborne)})`;
  ctx.lineWidth = 1;
  for (let i = 0; i < 7; i++) {
    const half = scale * (halfWide * 1.15 + .1) * (1 - .2 * airborne) * (1 - i * .13), y = shadowY + i * 2.2;
    ctx.beginPath(); ctx.moveTo(cx - half, y); ctx.lineTo(cx + half, y); ctx.stroke();
  }
  for (const s of strands) {
    const p0 = Math.min(1, Math.max(0, (morph - STAGGER * s.delay) / (1 - STAGGER)));
    let depth = 0, mid = 0;
    ctx.beginPath();
    for (let k = 0; k < POINTS; k++) {
      // Each point sets off a moment after the one before, so a line bends like
      // a thread on its way instead of sliding across stiffly.
      const p = ease(Math.min(1, Math.max(0, (p0 * (1 + TRAIL) - TRAIL * k / (POINTS - 1))))), arc = Math.sin(Math.PI * p);
      if (k === POINTS >> 1) mid = p;
      let x = lerp(s.a[k][0], s.b[k][0], p), y = lerp(s.a[k][1], s.b[k][1], p), z = lerp(s.a[k][2], s.b[k][2], p);
      // On the way, lines swing out a little and drag behind the turn.
      const swing = -SWIRL * arc, cs = Math.cos(swing), sn = Math.sin(swing), out = 1 + BULGE * arc;
      [x, z] = [(x * cs + z * sn) * out, (-x * sn + z * cs) * out];
      y += lift + .05 * arc;
      const x1 = x * cosYaw + z * sinYaw, z1 = -x * sinYaw + z * cosYaw, y1 = y * cosPitch - z1 * sinPitch, z2 = y * sinPitch + z1 * cosPitch;
      const f = DISTANCE / (DISTANCE - z2) * scale;
      depth += z2;
      if (k) ctx.lineTo(cx + x1 * f, cy - y1 * f); else ctx.moveTo(cx + x1 * f, cy - y1 * f);
    }
    const ink = lerp(s.inkA, s.inkB, mid);
    if (ink < .01) continue;
    const near = Math.min(1, Math.max(0, (depth / POINTS + 1.1) / 2.2)), accent = lerp(s.accentA, s.accentB, mid);
    ctx.strokeStyle = `rgba(${INK.map((c, j) => Math.round(lerp(c, ORANGE[j], accent))).join(',')},${(.22 + .7 * near) * FADE * ink})`;
    ctx.lineWidth = lerp(1.1 + near * .5, 1.7, accent) * weight;
    ctx.stroke();
  }
}
