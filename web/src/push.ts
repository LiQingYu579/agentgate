import { api } from './api'
import { h } from './dom'

function applicationKey(value: string) {
  const b64 = value.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(value.length / 4) * 4, '=')
  return Uint8Array.from(atob(b64), (character) => character.charCodeAt(0)).buffer
}

export function pushSettings() {
  const controller = new AbortController()
  const signal = controller.signal
  const message = h('p', { class: 'hint', role: 'status' })
  const button = h('button', { type: 'button', class: 'small secondary', hidden: true }, '开启通知')
  const section = h('div', { class: 'push-settings' }, message, button)
  let registration: ServiceWorkerRegistration
  let key: ArrayBuffer
  let subscription: PushSubscription | null = null
  let enabled = false

  const render = () => {
    button.textContent = enabled ? '关闭通知' : '开启通知'
    message.textContent = enabled ? '本设备已开启等待提醒' : 'Codex 等你时通知本设备'
  }

  const initialize = async () => {
    if (!window.isSecureContext) {
      message.textContent = '锁屏通知需要使用 HTTPS 地址。'
      return
    }
    const isIOS = /iPad|iPhone|iPod/.test(navigator.userAgent) ||
      (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
    if (isIOS && !matchMedia('(display-mode: standalone)').matches &&
        !(navigator as Navigator & { standalone?: boolean }).standalone) {
      message.textContent = '在 Safari 把网页添加到主屏幕，再从图标打开以开启通知。'
      return
    }
    if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) {
      message.textContent = '当前浏览器无法注册锁屏通知。'
      return
    }
    try {
      const config = await api.pushConfig(signal)
      if (!config.enabled || !config.public_key) {
        message.textContent = '此网关尚未配置 HTTPS 通知入口。'
        return
      }
      key = applicationKey(config.public_key)
      await navigator.serviceWorker.register('/sw.js')
      registration = await navigator.serviceWorker.ready
      subscription = await registration.pushManager.getSubscription()
      if (subscription) enabled = (await api.pushStatus(subscription.endpoint, signal)).active
      if (signal.aborted) return
      render()
      button.hidden = false
    } catch {
      if (!signal.aborted) message.textContent = '通知设置加载失败，可以刷新页面重试。'
    }
  }

  button.addEventListener('click', async () => {
    button.disabled = true
    try {
      if (enabled && subscription) {
        await api.pushDisable(subscription.endpoint, signal)
        enabled = false
        await subscription.unsubscribe()
        subscription = null
      } else {
        // Safari 要求 subscribe 直接由点击触发。前面的初始化已经拿到了注册和公钥。
        subscription = await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key })
        await api.pushEnable(subscription.toJSON(), signal)
        enabled = true
      }
      if (!signal.aborted) render()
    } catch {
      if (!signal.aborted) {
        render()
        message.textContent = Notification.permission === 'denied'
          ? '通知权限已关闭，可在设备设置里重新允许。'
          : '未能更新通知设置，请重试。'
      }
    } finally {
      button.disabled = false
    }
  })
  void initialize()
  return { section, dispose: () => controller.abort() }
}
