// SPDX-License-Identifier: GPL-3.0-or-later

// Opens a screenshot full size over the page instead of navigating to the
// image. Without JavaScript the links still lead to the PNG itself.
(() => {
  const dialog = document.createElement("dialog");
  dialog.className = "zoomed";
  const big = document.createElement("img");
  dialog.append(big);
  document.body.append(dialog);

  // Any click closes it; Esc is handled by <dialog> itself.
  dialog.addEventListener("click", () => dialog.close());
  dialog.addEventListener("close", () => big.removeAttribute("src"));

  for (const link of document.querySelectorAll("a.zoom")) {
    link.addEventListener("click", (e) => {
      if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      e.preventDefault();
      const small = link.querySelector("img");
      big.src = small.currentSrc || link.href; // the light or dark image, whichever is shown
      big.alt = small.alt;
      dialog.showModal();
    });
  }
})();
