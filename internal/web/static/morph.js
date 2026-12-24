// morph changes a piece of the page into new HTML while keeping the elements
// that stay the same, so that a slider can be dragged while the page updates.
export function morph(target, html) {
  const next = document.createElement("template");
  next.innerHTML = html;
  children(target, next.content);
}

function children(from, to) {
  let old = from.firstChild;
  for (const want of [...to.childNodes]) {
    if (old && old.nodeType === want.nodeType && old.nodeName === want.nodeName && old.id === want.id) {
      const after = old.nextSibling;
      node(old, want);
      old = after;
    } else {
      from.insertBefore(want, old);
    }
  }
  while (old) {
    const after = old.nextSibling;
    old.remove();
    old = after;
  }
}

function node(old, want) {
  if (old.nodeType !== Node.ELEMENT_NODE) {
    if (old.nodeValue !== want.nodeValue) old.nodeValue = want.nodeValue;
    return;
  }
  for (const a of [...old.attributes]) {
    if (!want.hasAttribute(a.name) && !(old.nodeName === "DETAILS" && a.name === "open")) old.removeAttribute(a.name);
  }
  for (const a of want.attributes) {
    if (old.getAttribute(a.name) !== a.value) old.setAttribute(a.name, a.value);
  }
  if (old.nodeName === "INPUT") {
    if (old.type === "checkbox") old.checked = want.hasAttribute("checked");
    else if (old !== document.activeElement && old.value !== want.getAttribute("value")) old.value = want.getAttribute("value") ?? "";
  } else if (old.nodeName === "TEXTAREA") {
    if (old !== document.activeElement && old.value !== want.textContent) old.value = want.textContent;
    return;
  }
  children(old, want);
}
