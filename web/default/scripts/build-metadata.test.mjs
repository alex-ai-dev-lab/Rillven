/* Copyright (C) 2026 Rillven contributors. SPDX-License-Identifier: AGPL-3.0-or-later */
import { fileURLToPath } from 'node:url'
import { loadConfig } from '@rsbuild/core'
import { expect, test } from 'bun:test'

const key = 'VITE_REACT_APP_VERSION'
const entry = fileURLToPath(new URL('../src/lib/build-metadata.ts', import.meta.url))

test('production defines carry only the requested version into the browser helper', async () => {
  const before = process.env[key]
  try {
    for (const version of ['v9.8.7-rc.2', '']) {
      process.env[key] = version
      const { content } = await loadConfig({ envMode: 'production' })
      const define = content.source.define
      expect(define['import.meta.env.' + key]).toBe(JSON.stringify(version))
      expect(define['import.meta.env']).toBeUndefined()

      // Reading the TypeScript directly in Bun can mask a missing browser substitution.
      const result = await Bun.build({ entrypoints: [entry], target: 'browser', define })
      expect(result.success).toBe(true)
      const source = await result.outputs[0].text()
      if (version) expect(source).toContain(version)
      expect(source).not.toContain('import.meta.env.' + key)
    }
  } finally {
    if (before === undefined) delete process.env[key]
    else process.env[key] = before
  }
})
