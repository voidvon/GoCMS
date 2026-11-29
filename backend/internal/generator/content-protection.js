(() => {
  const script = document.currentScript
  if (script && script.hasAttribute("data-gocms-devtools-lang")) {
    startDevToolsDetection(script.getAttribute("data-gocms-devtools-lang"))
    if (script.hasAttribute("data-gocms-devtools-only")) return
  }

  if (!document.body || !document.createTreeWalker || !window.NodeFilter) return
  const comments = document.createTreeWalker(document.body, NodeFilter.SHOW_COMMENT)
  let start
  let end
  for (let node = comments.nextNode(); node; node = comments.nextNode()) {
    if (node.data === "gocms-copy-start") start = node
    if (node.data === "gocms-copy-end") {
      end = node
      break
    }
  }
  if (!start || !end || start.parentNode !== end.parentNode) return

  const unrestricted = "a[href], pre, code, form, input, textarea, select, button, [contenteditable], [role='textbox']"
  document.addEventListener("copy", event => {
    const selection = document.getSelection()
    if (event.defaultPrevented || !selection || selection.rangeCount !== 1 || selection.isCollapsed) return
    if (!start.isConnected || start.parentNode !== end.parentNode) return
    if (document.activeElement && document.activeElement.closest(unrestricted)) return

    const selected = selection.getRangeAt(0)
    const body = document.createRange()
    body.setStartAfter(start)
    body.setEndBefore(end)
    if (!body.isPointInRange(selected.startContainer, selected.startOffset) ||
        !body.isPointInRange(selected.endContainer, selected.endOffset)) return

    const ancestor = selected.commonAncestorContainer
    const element = ancestor.nodeType === Node.ELEMENT_NODE ? ancestor : ancestor.parentElement
    if (!element || element.closest(unrestricted)) return
    for (const control of element.querySelectorAll(unrestricted)) {
      if (selected.intersectsNode(control)) return
    }

    event.preventDefault()
  })

  function startDevToolsDetection(language) {
    const library = window.goCMSDevtoolsDetector
    if (!library || !window.Promise || typeof document.hidden !== "boolean") return

    const { erudaChecker, elementIdChecker, devtoolsFormatterChecker, performanceChecker } = library.checkers
    // Use the browser-specific checks without running debugger statements.
    const detector = new library.DevtoolsDetector({
      checkers: [erudaChecker, elementIdChecker, devtoolsFormatterChecker, performanceChecker],
    })
    detector.setDetectDelay(3000)

    let activePage = true
    function syncDetection() {
      if (activePage && !document.hidden) detector.launch()
      else detector.stop()
    }
    function onPageShow() {
      activePage = true
      syncDetection()
    }
    function onPageHide() {
      activePage = false
      syncDetection()
    }
    function onDetection(isOpen) {
      if (!isOpen || !activePage || document.hidden || !document.body) return
      detector.removeListener(onDetection)
      detector.stop()
      document.removeEventListener("visibilitychange", syncDetection)
      window.removeEventListener("pageshow", onPageShow)
      window.removeEventListener("pagehide", onPageHide)
      showDevToolsNotice(language || document.documentElement.lang)
    }

    detector.addListener(onDetection)
    document.addEventListener("visibilitychange", syncDetection)
    window.addEventListener("pageshow", onPageShow)
    window.addEventListener("pagehide", onPageHide)
    syncDetection()
  }

  function showDevToolsNotice(language) {
    let lang = "en"
    let message = "Developer tools detected."
    let closeLabel = "Dismiss"
    if (/^zh-(?:hant|tw|hk|mo)(?:-|$)/i.test(language)) {
      lang = "zh-Hant"
      message = "偵測到開發者工具。"
      closeLabel = "關閉"
    } else if (/^zh(?:-|$)/i.test(language)) {
      lang = "zh-Hans"
      message = "检测到开发者工具。"
      closeLabel = "关闭"
    }

    const notice = document.createElement("div")
    notice.lang = lang
    notice.setAttribute("data-gocms-devtools-notice", "")
    Object.assign(notice.style, {
      position: "fixed",
      right: "1rem",
      bottom: "1rem",
      zIndex: "1000",
      display: "flex",
      alignItems: "center",
      maxWidth: "calc(100% - 2rem)",
      boxSizing: "border-box",
      padding: "0.65rem 0.9rem",
      border: "1px solid #475569",
      borderRadius: "0.5rem",
      backgroundColor: "#1e293b",
      color: "#fff",
      font: "14px/1.4 system-ui, sans-serif",
    })

    const text = document.createElement("span")
    text.setAttribute("role", "status")
    text.textContent = message
    const dismiss = document.createElement("button")
    dismiss.type = "button"
    dismiss.style.marginLeft = "0.75rem"
    dismiss.textContent = closeLabel
    dismiss.addEventListener("click", () => notice.parentNode.removeChild(notice))
    notice.appendChild(text)
    notice.appendChild(dismiss)
    document.body.appendChild(notice)
  }
})()
