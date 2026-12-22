import { get, put, BlobPreconditionFailedError } from '@vercel/blob'
import { execFile } from 'node:child_process'
import { mkdtemp, mkdir, readdir, readFile, writeFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

// A small single-author site stores one atomic snapshot. Never acknowledge
// an edit before storage confirms it, or overwrite another writer's changes.
const key = 'microblog-v1.json'
const access = 'private'

async function restore(dir, snapshot) {
  await mkdir(join(dir, 'uploads'))
  if (!snapshot) return
  const { db, uploads } = await new Response(snapshot.stream).json()
  if (!db || !Array.isArray(uploads)) throw Error('Invalid snapshot')
  await writeFile(join(dir, 'blog.db'), db, 'base64')
  for (const [name, data] of uploads) {
    if (!/^[\w.-]+$/.test(name) || name.startsWith('.')) throw Error('Invalid upload')
    await writeFile(join(dir, 'uploads', name), data, 'base64')
  }
}

async function save(dir, previous) {
  const db = await readFile(join(dir, 'blog.db'), 'base64')
  const uploads = []
  for (const name of await readdir(join(dir, 'uploads'))) {
    uploads.push([name, await readFile(join(dir, 'uploads', name), 'base64')])
  }
  const condition = previous ? { ifMatch: previous.blob.etag } : { allowOverwrite: false }
  await put(key, JSON.stringify({db, uploads}), {access, addRandomSuffix:false, ...condition})
}

function run(dir, input) {
  return new Promise((resolve, reject) => {
    const proc = execFile(join(process.cwd(), 'bin/blog'), ['-data', dir, 'request'], {
      timeout: 45000, maxBuffer: 24 * 1024 * 1024,
      env: { MICROBLOG_SETUP_TOKEN: process.env.MICROBLOG_SETUP_TOKEN }
    }, (err, stdout) => err ? reject(err) : resolve(stdout))
    proc.stdin.on('error', reject)
    proc.stdin.end(JSON.stringify(input))
  })
}

export default {
  async fetch(req) {
    if (process.env.VERCEL_ENV !== 'production') return new Response('Production only', {status:403})
    const url = new URL(req.url)
    const dir = await mkdtemp(join(tmpdir(), 'blog-'))
    try {
      // Compression produces a weak ETag, which cannot be used for If-Match.
      const snapshot = await get(key, {access, useCache:false, headers:{'accept-encoding':'identity'}})
      if (snapshot && (!snapshot.blob.etag || snapshot.blob.etag.startsWith('W/'))) throw Error('Missing strong ETag')
      await restore(dir, snapshot)
      const result = JSON.parse(await run(dir, {
        method:req.method, base:url.origin, path:url.pathname + url.search,
        type:req.headers.get('content-type'), cookie:req.headers.get('cookie'),
        ip:req.headers.get('x-real-ip'), body:Buffer.from(await req.arrayBuffer()).toString('base64')
      }))
      if (result.Save && result.Status < 500) await save(dir, snapshot)
      const headers = new Headers()
      for (const [key, values] of Object.entries(result.Headers))
        for (const value of values) headers.append(key, value)
      const body = req.method === 'HEAD' || [204,304].includes(result.Status) ? null : Buffer.from(result.Body || '', 'base64')
      return new Response(body, {status:result.Status, headers})
    } catch (error) {
      if (error instanceof BlobPreconditionFailedError) return new Response('Concurrent edit. Reload and retry.', {status:409})
      console.error('Microblog request failed', error.name, error.code)
      return new Response('Microblog temporarily unavailable', {status:503})
    } finally {
      await rm(dir, {recursive:true, force:true})
    }
  }
}
