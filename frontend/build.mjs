// Docker runs this at build time. Go serves the self-contained bundle at runtime.
// Bun's minifier removes vendor comments; retain the shipped libraries' licenses.
const licenses = await Promise.all(['react', 'react-dom', 'scheduler'].map(async name => {
  const license = await Bun.file(`node_modules/${name}/LICENSE`).text();
  return `/*! ${name}\n${license.replaceAll('*/', '* /')}\n*/`;
}));
const result = await Bun.build({
  entrypoints: ['src/main.tsx'],
  outdir: '../internal/web/static',
  naming: 'app.js',
  target: 'browser',
  format: 'esm',
  jsx: { runtime: 'automatic', development: false },
  minify: true,
  splitting: false,
  sourcemap: 'none',
  banner: licenses.join('\n'),
  define: { 'process.env.NODE_ENV': '"production"' },
});
if (!result.success) throw new AggregateError(result.logs, 'Frontend build failed');
for (const output of result.outputs) console.log(`Built ${output.path} (${output.size} bytes)`);
