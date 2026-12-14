import { readFileSync, writeFileSync } from 'node:fs'

const root = new URL('../', import.meta.url)
const file = new URL('VERSION', root)
const version = (process.argv[2] ?? readFileSync(file, 'utf8')).trim()
if (process.argv.length > 3 || !/^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$/.test(version)) {
  throw new Error('Expected a version such as 1.2.3')
}

for (const name of ['package.json', 'package-lock.json']) {
  const path = new URL(`frontend/${name}`, root)
  const pkg = JSON.parse(readFileSync(path, 'utf8'))
  pkg.version = version
  if (name === 'package-lock.json') pkg.packages[''].version = version
  writeFileSync(path, JSON.stringify(pkg, null, 2) + '\n')
}
writeFileSync(new URL('backend/usecase/backup/VERSION', root), version + '\n')
writeFileSync(file, version + '\n')
console.log(`Synchronized project version to ${version}`)
