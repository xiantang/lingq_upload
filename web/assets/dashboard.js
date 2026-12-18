for (const event of ['htmx:responseError', 'htmx:sendError', 'htmx:timeout']) {
  document.addEventListener(event, () => {
    document.getElementById('request-error').hidden = false
  })
}
document.addEventListener('htmx:afterSettle', () => {
  document.getElementById('main').focus({preventScroll: true})
})

// Fetch the same filtered page from the dashboard. The Mac's timer owns the
// LingQ requests, regardless of how many devices are looking at discovery.
let refreshingChecks = false
async function refreshGradedChecks() {
  if (refreshingChecks || document.hidden || location.pathname !== '/discovery') return
  const selector = 'section[data-state="graded"]'
  const list = document.querySelector(selector)
  if (!list) return
  const url = location.href
  refreshingChecks = true
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(), 15000)
  try {
    const response = await fetch(url, {
      mode: 'same-origin', redirect: 'error', cache: 'no-store', signal: controller.signal
    })
    if (!response.ok) return
    const page = new DOMParser().parseFromString(await response.text(), 'text/html')
    const updated = page.querySelector(selector)
    if (!updated || !list.isConnected || location.href !== url) return
    // Leave filters, scroll position and unchanged links alone. Only use a
    // result for the same source record and title.
    const rows = list.querySelectorAll('.graded-row')
    const pairs = Array.from(rows, row => [row, page.getElementById(row.id)])
    if (rows.length !== updated.querySelectorAll('.graded-row').length ||
        pairs.some(([row, next]) => !updated.contains(next) ||
          row.querySelector('h3').textContent !== next.querySelector('h3').textContent)) return
    for (const [row, next] of pairs) {
      for (const part of ['.graded-check', '.graded-links']) {
        const current = row.querySelector(part)
        const change = next.querySelector(part)
        if (current && !change) current.remove()
        if (!current && change) row.append(change)
        if (current && change && !current.isEqualNode(change)) current.replaceWith(change)
      }
    }
    list.querySelector('.graded-summary').replaceWith(updated.querySelector('.graded-summary'))
  } catch {
    // Keep the last timestamp and result visible if a background read fails.
  } finally {
    clearTimeout(timeout)
    refreshingChecks = false
  }
}
setInterval(refreshGradedChecks, 60000)
document.addEventListener('visibilitychange', refreshGradedChecks)
