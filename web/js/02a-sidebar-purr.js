  // A running mark has a fixed slot. Keep its SVG out of the row's serialized
  // HTML (used for patching) and out of the many local rules for toolbar SVGs.
  if (typeof HTMLElement !== "undefined" && typeof customElements !== "undefined") {
    const purr = document.createElement("template");
    purr.innerHTML = `
      <style>
        svg { display: block; width: 100%; height: 100%; overflow: visible; fill: var(--purr-ink, light-dark(#128577, #5cdbbe)); }
        rect {
          transform-origin: center; transform-box: fill-box;
          animation: var(--purr-motion, none);
          animation-delay: calc(var(--purr-delay, 0s) - 1.8s + var(--i) * .13s);
          animation-play-state: var(--purr-play, running);
        }
        @keyframes purr {
          0%, 45%, 100% { transform: scaleY(.65); }
          14% { transform: scaleY(1.12); }
          29% { transform: scaleY(.43); }
          63% { transform: scaleY(.92); }
          78% { transform: scaleY(.53); }
        }
      </style>
      <svg aria-hidden="true" viewBox="0 0 20 20">
        ${[4, 9, 15, 9, 4].map((height, i) =>
          `<rect style="--i:${i}" x="${1 + i * 3.85}" y="${10 - height / 2}" width="2.62" height="${height}" rx="1.31"/>`
        ).join("")}
      </svg>`;

    // Paint on insertion. A mark that scrolls out of view keeps its phase.
    const viewport = new IntersectionObserver(entries => {
      for (const { target, isIntersecting } of entries) {
        target.inViewport = isIntersecting;
        target.shadowRoot.querySelector("svg").style.setProperty("--purr-play", isIntersecting ? "" : "paused");
      }
    });
    customElements.define("calico-purr", class extends HTMLElement {
      connectedCallback() {
        if (!this.shadowRoot) this.attachShadow({ mode: "open" }).append(purr.content.cloneNode(true));
        viewport.observe(this);
      }
      disconnectedCallback() { viewport.unobserve(this); }
    });
  }
