// Web Push only. The worker has no fetch handler or offline cache.
self.addEventListener('push', (event) => {
  let data
  try {
    data = event.data?.json()
  } catch {
    data = null
  }
  const target = typeof data?.target === 'string' && /^\/#\/term\/\d+\/[A-Za-z0-9_-]{1,64}\?from=attention(?:&task=\d+&role=(?:lead|reviewer))?$/.test(data.target)
    ? data.target : '/#/hosts'
  const tag = typeof data?.tag === 'string' && /^[a-f0-9]{24}$/.test(data.tag) ? data.tag : 'agentgate-attention'
  event.waitUntil(self.registration.showNotification('AgentGate', {
    body: 'Codex 有一项需要你处理。', icon: '/icons/agentgate-192.png', tag, data: { target },
  }))
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const route = event.notification.data?.target
  const target = new URL(typeof route === 'string' && route.startsWith('/#/') ? route : '/#/hosts', self.location.origin)
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
    const existing = windows.find((client) => client.url === target.href)
      ?? windows.find((client) => new URL(client.url).origin === self.location.origin)
    if (existing) {
      try {
        const next = existing.url === target.href ? existing : await existing.navigate(target.href)
        if (next) {
          if (existing.url === target.href) {
            next.postMessage({ type: 'agentgate:notification-open', hash: target.hash })
          }
          await next.focus()
          return
        }
      } catch {
        // A closing tab cannot be reused.
      }
    }
    await self.clients.openWindow(target.href)
  })())
})
