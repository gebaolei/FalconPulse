import fs from 'node:fs'
import { parse, compileScript, compileTemplate } from 'vue/compiler-sfc'

const files = [
  'src/App.vue',
  'src/views/NodeBoardView.vue',
  'src/views/NodeDetailView.vue',
  'src/views/AlertsView.vue',
  'src/views/SettingsView.vue'
]

let bad = 0
for (const f of files) {
  const src = fs.readFileSync(f, 'utf8')
  const { descriptor, errors } = parse(src, { filename: f })
  if (errors.length) {
    console.log(`✗ ${f} parse errors:`, errors.map(e => e.message))
    bad++
    continue
  }
  const id = f.replace(/\W/g, '')
  const script = compileScript(descriptor, { id, inlineTemplate: false })
  const tpl = compileTemplate({
    source: descriptor.template.content,
    filename: f,
    id,
    compilerOptions: { bindingMetadata: script.bindings }
  })
  if (tpl.errors.length) {
    console.log(`✗ ${f} template errors:`, tpl.errors.map(e => String(e)))
    bad++
    continue
  }
  const unresolved = new Set(
    [...tpl.code.matchAll(/_ctx\.([A-Za-z_$][\w$]*)/g)].map(m => m[1])
  )
  const ignored = new Set(['$route', '$router'])
  const suspects = [...unresolved].filter(n => !ignored.has(n))
  console.log(`${suspects.length ? '⚠' : '✓'} ${f}  bindings=${Object.keys(script.bindings || {}).length}${suspects.length ? '  未在 setup 中定义的标识符: ' + suspects.join(', ') : ''}`)
  if (suspects.length) bad++
}
process.exit(bad ? 1 : 0)
