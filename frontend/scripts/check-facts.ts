// Fails while a fact in src/facts.ts is still empty, so the privacy policy, the
// terms and the contact page never reach the server with placeholders in them.
// The release workflow runs it; main keeps building without.
//   bun scripts/check-facts.ts
import { missingFacts } from '../src/facts';

const missing = missingFacts();
if (missing.length) {
  console.error(`Fill in these facts in frontend/src/facts.ts before releasing: ${missing.join(', ')}`);
  process.exit(1);
}
console.log('Every fact in frontend/src/facts.ts is filled in.');
