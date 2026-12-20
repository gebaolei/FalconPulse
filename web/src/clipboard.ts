/**
 * 剪贴板写入（兼容非 HTTPS 场景）
 *
 * 浏览器只在「安全上下文」（HTTPS 或 localhost）暴露可用的 Clipboard API，
 * 通过 http://内网IP:8080 或 http 域名访问时 navigator.clipboard.writeText
 * 会直接抛错 / 被拒绝，表现为「复制命令」按钮没反应。
 * 这里在失败时回退到隐藏 textarea + execCommand('copy')。
 */
export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false

  // 1) 优先尝试异步 Clipboard API
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // 继续走回退方案
    }
  }

  // 2) 回退：隐藏 textarea + execCommand（HTTP 环境可用）
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.cssText = 'position:fixed;top:-9999px;left:-9999px;width:1px;height:1px;opacity:0;'
    document.body.appendChild(ta)
    ta.select()
    ta.setSelectionRange(0, text.length)
    const ok = document.execCommand && document.execCommand('copy')
    document.body.removeChild(ta)
    return !!ok
  } catch {
    return false
  }
}
