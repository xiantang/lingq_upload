for (const event of ['htmx:responseError', 'htmx:sendError', 'htmx:timeout']) {
  document.addEventListener(event, () => {
    document.getElementById('request-error').hidden = false
  })
}
document.addEventListener('htmx:afterSettle', () => {
  document.getElementById('main').focus({preventScroll: true})
})
