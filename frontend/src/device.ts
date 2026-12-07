// Whether the page has a mouse, in the media query style.css uses for hover,
// for the one choice the CSS can't make: opening Telegram in a new tab with a
// QR code, or showing a link to tap on a phone (#35).
export const mouseQuery = '(hover: hover) and (pointer: fine)'; // i18n-ignore: a media query

// Without matchMedia (the tests' jsdom), the page counts as having a mouse.
export const hasMouse = () => typeof window.matchMedia === 'function' ? window.matchMedia(mouseQuery).matches : true;
