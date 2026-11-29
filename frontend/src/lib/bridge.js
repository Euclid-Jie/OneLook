// Thin bridge to the Wails bindings.
//
// In a real Wails window the runtime injects `window.go.main.App.<Method>` (and
// `window.runtime` for the event bus) before the page loads; in `vite dev`
// neither exists, so the store degrades to "not connected" instead of throwing.
//
// The lookups happen at call time (not at module load) so tests can install a
// fake `window.go` and assert that the real Wails path is used.

const NOT_CONNECTED = 'OneLook 后端未连接（在 wails dev/build 之外运行前端时正常）'

export function bindings() {
  const go = globalThis.go
  const app = go && go.main && go.main.App
  if (app && typeof app === 'object') return app
  return null
}

export function isConnected() {
  return bindings() !== null
}

// hasBinding reports whether one method is exposed by this build.
export function hasBinding(method) {
  const app = bindings()
  return Boolean(app && typeof app[method] === 'function')
}

export async function invoke(method, ...args) {
  const app = bindings()
  if (!app || typeof app[method] !== 'function') {
    throw new Error(`${NOT_CONNECTED}：缺少 binding ${method}`)
  }
  const result = app[method](...args)
  return result instanceof Promise ? result : Promise.resolve(result)
}

// on subscribes to a backend event and returns the unsubscribe function.
export function on(event, handler) {
  const runtime = globalThis.runtime
  if (runtime && typeof runtime.EventsOn === 'function') {
    const off = runtime.EventsOn(event, handler)
    return typeof off === 'function' ? off : () => {}
  }
  return () => {}
}
