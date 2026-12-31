// The bot and the pot are the "Cute" map style of Clue (https://github.com/justbiar/clue),
// Copyright (c) 2026 justbiar, MIT License; see THIRD_PARTY_LICENSES.md. Adapted for
// AgentSync: English class names, and no inline styles because the page forbids them.

const INK = "#4b3a57";
const POT_BODY = "M-33 -22C-53 2 -40 41 0 41C40 41 53 2 33 -22Z";

const svg = (box, body) => `<svg viewBox="${box}" aria-hidden="true">${body}</svg>`;

export const BOT = svg("0 -10 64 80", `
  <g class="leg left"><path d="M16 55h10v10c0 2.8 2.2 5 5 5H18.5c-1.6 0-2.5-1.2-2.5-3z" fill="${INK}"/></g>
  <g class="leg right"><path d="M30 55h10v10c0 2.8 2.2 5 5 5H32.5c-1.6 0-2.5-1.2-2.5-3z" fill="${INK}"/></g>
  <g class="body">
    <rect x="6" y="38" width="11" height="17" rx="5" fill="#f7d27a" stroke="${INK}" stroke-width="2.5"/>
    <path d="M9 44h5" stroke="${INK}" stroke-width="2" stroke-linecap="round"/>
    <g class="arm left"><rect x="11" y="42" width="9" height="14" rx="4.5" class="tint" stroke="${INK}" stroke-width="2.5"/></g>
    <rect x="14" y="36" width="30" height="23" rx="11.5" class="tint" stroke="${INK}" stroke-width="2.5"/>
    <ellipse cx="32" cy="49" rx="7.5" ry="5.5" fill="#fff" opacity=".42"/>
    <path d="M19 38.5h20" stroke="#ffd9e4" stroke-width="3.2" stroke-linecap="round"/>
    <g class="antenna"><path d="M29 7C26 0 21 -3 17 -3.5" fill="none" stroke="${INK}" stroke-width="2.6" stroke-linecap="round"/><circle cx="16" cy="-3.5" r="4.5" fill="#ffd45e" stroke="${INK}" stroke-width="2.3"/><circle cx="14.7" cy="-4.8" r="1.4" fill="#fff"/></g>
    <circle cx="52.5" cy="23.5" r="3.8" class="tint" stroke="${INK}" stroke-width="2.4"/>
    <rect x="10" y="6" width="44" height="33" rx="16" fill="#fffaf2" stroke="${INK}" stroke-width="2.6"/>
    <circle cx="10.5" cy="23.5" r="5" class="tint" stroke="${INK}" stroke-width="2.5"/>
    <circle cx="10.5" cy="23.5" r="1.8" fill="#fff" opacity=".65"/>
    <path d="M18 11.500Q24 8.5 32 9" fill="none" stroke="#fff" stroke-width="3" stroke-linecap="round"/>
    <rect x="18" y="13" width="33" height="21" rx="10" fill="#503e66"/>
    <g class="eyes" fill="#b8f5ff"><ellipse cx="28" cy="22.5" rx="3.3" ry="4.5"/><ellipse cx="42" cy="22.5" rx="3" ry="4.4"/><circle cx="29.1" cy="20.8" r="1.2" fill="#fff"/><circle cx="43" cy="20.8" r="1.1" fill="#fff"/></g>
    <path d="M32.5 28Q35.5 31 38.5 28" fill="none" stroke="#b8f5ff" stroke-width="2" stroke-linecap="round"/>
    <ellipse cx="22.5" cy="28.5" rx="2.6" ry="1.6" fill="#ff9fb8"/><ellipse cx="46.5" cy="28.5" rx="2.3" ry="1.5" fill="#ff9fb8"/>
    <g class="paper"><g transform="rotate(9 49 46)"><path d="M40 35h13l5 5v17a2.5 2.5 0 0 1-2.5 2.5h-15.5a2.5 2.5 0 0 1-2.5-2.5V37.5A2.5 2.5 0 0 1 40 35Z" fill="#fffdf8" stroke="${INK}" stroke-width="2.2" stroke-linejoin="round"/><path d="M53 35v5h5" fill="#f2e6d5" stroke="${INK}" stroke-width="1.8" stroke-linejoin="round"/><path d="M42 44h11M42 48.500h11M42 53h7" stroke="#f0a35c" stroke-width="2.1" stroke-linecap="round"/></g></g>
    <g class="arm right"><rect x="36" y="42" width="13" height="9" rx="4.5" class="tint" stroke="${INK}" stroke-width="2.5"/></g>
  </g>
  <text class="zzz" x="50" y="3" font-size="13" font-weight="800" fill="#8d7bb5">z</text>`);

let pots = 0;

// Every pot needs its own clip path id.
export const pot = () => {
  const id = `pot${++pots}`;
  return svg("-50 -50 100 100", `
  <clipPath id="${id}"><path d="${POT_BODY}"/></clipPath>
  <ellipse cx="0" cy="44.5" rx="34" ry="5" fill="${INK}" opacity=".14"/>
  <ellipse cx="-19" cy="41.5" rx="9" ry="5.5" fill="${INK}"/><ellipse cx="19" cy="41.5" rx="9" ry="5.5" fill="${INK}"/>
  <path d="M-36 -9c-12 0-12 18 0 18" fill="#ffd9e4" stroke="${INK}" stroke-width="3.5" stroke-linecap="round"/><path d="M36 -9c12 0 12 18 0 18" fill="#ffd9e4" stroke="${INK}" stroke-width="3.5" stroke-linecap="round"/>
  <path d="${POT_BODY}" fill="#fff9ee"/>
  <g clip-path="url(#${id})"><g class="liquid tint"><path d="M-110 0Q-97.5 -5 -85 0T-60 0T-35 0T-10 0T15 0T40 0T65 0T90 0V90H-110Z"/><path d="M-110 0Q-97.5 -5 -85 0T-60 0T-35 0T-10 0T15 0T40 0T65 0T90 0v5.500Q77.5 1 65 5.500T40 5.500T15 5.500T-10 5.500T-35 5.500T-60 5.500T-85 5.500T-110 5.500Z" class="foam" fill="#fff" opacity=".34"/></g>
    <g class="bubbles"><circle cx="-24" cy="34" r="4"/><circle cx="5" cy="34" r="3" class="b2"/><circle cx="24" cy="34" r="4.5" class="b3"/><circle cx="-8" cy="35" r="2.4" class="b4"/></g></g>
  <path d="M-33 -5C-36 7 -33 19 -26 26" fill="none" stroke="#fff" stroke-width="4.2" stroke-linecap="round" opacity=".78"/>
  <circle cx="-31" cy="-12.5" r="2.1" fill="#fff" opacity=".82"/>
  <path d="${POT_BODY}" fill="none" stroke="${INK}" stroke-width="3.5"/>
  <rect x="-39" y="-33" width="78" height="14" rx="7" fill="#ffd9e4" stroke="${INK}" stroke-width="3.5"/>
  <path d="M-29 -29h26" stroke="#fff" stroke-width="3" stroke-linecap="round" opacity=".72"/>
  <path d="M-30 -20.500h60" stroke="#e9a9bf" stroke-width="2" stroke-linecap="round"/>
  <g class="eyes" fill="${INK}"><ellipse cx="-15" cy="1" rx="4.2" ry="5.6"/><ellipse cx="15" cy="1" rx="4.2" ry="5.6"/><circle cx="-13.4" cy="-1.2" r="1.7" fill="#fff"/><circle cx="16.6" cy="-1.2" r="1.7" fill="#fff"/><circle cx="-16.5" cy="3" r=".9" fill="#fff" opacity=".7"/><circle cx="13.5" cy="3" r=".9" fill="#fff" opacity=".7"/></g>
  <path d="M-5.5 7Q0 12.5 5.5 7" fill="none" stroke="${INK}" stroke-width="2.6" stroke-linecap="round"/>
  <ellipse cx="-24.5" cy="9" rx="4.6" ry="2.8" fill="#ff9fb8"/><ellipse cx="24.5" cy="9" rx="4.6" ry="2.8" fill="#ff9fb8"/>`);
};
