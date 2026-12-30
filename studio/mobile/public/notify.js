self.addEventListener("push", (event) => {
  event.waitUntil(self.registration.showNotification("AgentGate", {
    body: event.data?.text() || "任务状态已更新",
  }));
});
self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil((async () => {
    const pages = await self.clients.matchAll({type:"window",includeUncontrolled:true});
    if (pages.length) return pages[0].focus();
    return self.clients.openWindow("/");
  })());
});
