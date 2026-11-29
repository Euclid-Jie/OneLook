// The bridge must use the real Wails runtime shape: `window.go.main.App.<Method>`
// for calls and `window.runtime.EventsOn` for push events.
//
// These tests install a fake `go` object (exactly what the Wails runtime injects)
// and assert the calls land there — the earlier hand-written shim only worked in
// `vite dev`.

import { afterEach, test } from 'node:test'
import assert from 'node:assert/strict'

import { bindings, hasBinding, invoke, isConnected, on } from '../src/lib/bridge.js'

function installWails({ methods = {}, runtime = null } = {}) {
  globalThis.go = { main: { App: { ...methods } } }
  if (runtime) globalThis.runtime = runtime
}

afterEach(() => {
  delete globalThis.go
  delete globalThis.runtime
})

test('invoke calls window.go.main.App.<Method>', async () => {
  const calls = []
  installWails({
    methods: {
      GetOccurrences: async (startMs, endMs) => {
        calls.push([startMs, endMs])
        return [{ id: 'o1' }]
      },
    },
  })

  assert.equal(isConnected(), true)
  assert.equal(bindings(), globalThis.go.main.App)
  assert.equal(hasBinding('GetOccurrences'), true)

  const result = await invoke('GetOccurrences', 1, 2)
  assert.deepEqual(calls, [[1, 2]])
  assert.deepEqual(result, [{ id: 'o1' }])
})

test('a synchronous binding result is wrapped in a promise', async () => {
  installWails({ methods: { GetSyncStatus: () => ({ state: 'idle' }) } })
  const status = await invoke('GetSyncStatus')
  assert.deepEqual(status, { state: 'idle' })
})

test('writes reach the Go binding with their arguments intact', async () => {
  const seen = []
  installWails({
    methods: {
      CreateSeries: (request) => {
        seen.push(['create', request])
        return { id: 's1', title: request.title }
      },
      OverrideOccurrence: (id, payload) => {
        seen.push(['override', id, payload])
        return { id }
      },
      ResetOccurrence: (id) => {
        seen.push(['reset', id])
        return { id, status: 'active' }
      },
      SaveSettings: (settings) => {
        seen.push(['save-settings', settings])
        return null
      },
    },
  })

  await invoke('CreateSeries', { title: '更新净值' })
  await invoke('OverrideOccurrence', 'o1', { startMs: 10, endMs: 20, allDay: false })
  await invoke('ResetOccurrence', 'o1')
  await invoke('SaveSettings', { wecomUsername: 'user' })

  assert.deepEqual(seen, [
    ['create', { title: '更新净值' }],
    ['override', 'o1', { startMs: 10, endMs: 20, allDay: false }],
    ['reset', 'o1'],
    ['save-settings', { wecomUsername: 'user' }],
  ])
})

test('without the Wails runtime the store stays disconnected', async () => {
  assert.equal(isConnected(), false)
  assert.equal(bindings(), null)
  await assert.rejects(() => invoke('GetOccurrences', 1, 2), /后端未连接/)
})

test('a missing binding is reported, not silently ignored', async () => {
  installWails({ methods: { GetSettings: () => ({}) } })
  assert.equal(hasBinding('GetSettings'), true)
  assert.equal(hasBinding('ResetOccurrence'), false)
  await assert.rejects(() => invoke('ResetOccurrence', 'o1'), /ResetOccurrence/)
})

test('on() subscribes through window.runtime.EventsOn', () => {
  const subscriptions = []
  const unsubscribed = []
  installWails({
    runtime: {
      EventsOn: (event, handler) => {
        subscriptions.push([event, handler])
        return () => unsubscribed.push(event)
      },
    },
  })

  const off = on('ui:open-settings', () => {})
  assert.equal(subscriptions.length, 1)
  assert.equal(subscriptions[0][0], 'ui:open-settings')
  assert.equal(typeof subscriptions[0][1], 'function')

  off()
  assert.deepEqual(unsubscribed, ['ui:open-settings'])
})

test('on() without a runtime returns a no-op unsubscribe', () => {
  const off = on('sync:status', () => {})
  assert.equal(typeof off, 'function')
  off() // must not throw
})
