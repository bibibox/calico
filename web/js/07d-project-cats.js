  // Keep the drawings out of keyed sidebar markup. Only the eyes and nose change under the lens.
  if (typeof HTMLElement !== "undefined" && typeof customElements !== "undefined") {
    const catHead = (search) => `
      <g class="cat-head" stroke="none" stroke-linecap="round" stroke-linejoin="round">
        <path fill="#fff4e5" stroke="#37312e" stroke-width="4.5" d="M8 68Q7 44 38 40C52 37 56 34 75 34Q106 33 114 47C122 57 124 64 124 77C125 95 109 108 93 115C78 122 55 123 40 120C22 117 5 104 4 86Q3 76 8 68Z"/>
        <path fill="#362f2c" d="M4 81C4 57 16 43 34 39Q46 37 52 37Q53 51 44 61C35 72 16 82 4 81Z"/>
        <path fill="#ff8b16" d="M63 36Q80 33 103 39L113 49Q119 56 120 62L111 65Q106 67 98 65C76 60 62 49 63 36Z"/>
        <g class="cat-left">
          <path fill="#362f2c" stroke="#362f2c" stroke-width="4.3" d="M8 70Q3 49 8 32Q11 22 19 24C29 26 38 33 45 40L27 60Z"/>
          <path stroke="#564840" stroke-width="1.7" d="M11 42Q10 28 20 28M26 30l3 2"/>
        </g>
        <g class="cat-right">
          <path fill="#ff8b16" stroke="#37312e" stroke-width="4.4" d="M72 34C77 24 93 8 101 9Q108 9 111 21C114 31 115 41 113.5 47"/>
          <path fill="#ff8b16" d="M74 35L98 19L111 47L107 57L80 49Z"/>
          <path stroke="#ffae49" stroke-width="1.7" d="M92 17Q101 9 104 16M88 21l-1.5 1.5"/>
        </g>
        <g transform="rotate(-11 65 75)">
          <g class="cat-flush" fill="#ffa38d"><ellipse cx="41" cy="85" rx="7" ry="4"/><ellipse cx="89" cy="85" rx="7" ry="4"/></g>
          <g stroke="#38312e" stroke-width="3.8">
            <path d="M34 81Q26 78 17 81M34 87Q24 87 19 91M96 81Q106 78 113 81M96 87Q106 87 111 91"/>
            <path class="cat-smile" d="M41 76Q47 65 53 76M77 76Q83 65 89 76"/>
            <path d="${search ? "M54 85h5" : "M62 85h5.6"}"/>
            <path class="cat-smile" stroke-width="2.9" d="M65 86Q60 95 56 89M65 86Q70 95 74 89"/>
          </g>
          <g class="cat-eyes" fill="#312b28">
            <path d="M44.5 73Q44 67 47 68Q50 68 50 75Q50 81 47 80Q44 80 44.5 73${search ? "M84 74C84 61 94 61 94 74C94 87 84 87 84 74" : "M80.5 73Q80 67 83 68Q86 68 86 75Q86 81 83 80Q80 80 80.5 73"}"/>
            <g class="cat-glint" fill="#fff"><circle cx="46.3" cy="71.5" r="1.35"/>
              ${search ? '<circle cx="87.5" cy="70.5" r="2.1"/>' : '<circle cx="82.3" cy="71.5" r="1.35"/>'}
            </g>
          </g>
        </g>
      </g>`;

    const searchCat = (head) => `
      <g transform="translate(32 48) rotate(9) scale(.61)" stroke="none" fill="var(--cat-track)">
        ${PAW_SVG_INNER}
      </g>
      <g transform="translate(53 27) rotate(21) scale(.61)" stroke="none" fill="var(--cat-track)">
        ${PAW_SVG_INNER}
      </g>
      <g class="plume">
        <path fill="#fff4e5" d="M67 139C39 145 16 133 15 108C14 91 25 78 35 80Q44 82 43 91C42 97 33 99 34 109Q35 125 68 117Z"/>
        <path stroke="none" fill="#ff8b16" d="M18 97Q25 79 35 82Q47 86 35 97L32 104Q27 98 18 97Z"/>
        <path stroke="none" fill="#37312e" d="M18 114Q24 111 32 111Q33 118 42 121Q36 127 34 133Q23 127 18 114Z"/>
      </g>
      <path fill="#fff4e5" d="M97 145C75 146 44 145 43 118C41 87 69 65 108 68C143 70 169 91 173 116C176 137 160 145 143 145Z"/>
      <path fill="#ff8b16" stroke="none" d="M45 115C43 92 66 70 98 70Q100 86 88 95Q79 99 75 109C70 119 52 122 45 115"/>
      <path stroke="none" fill="#37312e" d="M76 74Q94 66 106 70L111 83Q104 97 101 100Q83 98 76 74"/>
      <path stroke-width="3.3" d="M61 125C71 112 91 116 94 129M85 143Q83 130 92 130Q107 129 105 144"/>
      <path d="M115 116Q108 127 109 136Q110 147 128 146L151 146C169 146 170 126 157 124Q145 123 140 112" fill="#fff4e5"/>
      <path stroke-width="2.65" d="M146 145q-1-6 2-9M154 144q-1-6 2-8"/>
      <g class="snoop">
        <path stroke="#37312e" fill="#fff4e5" d="M147 116C150 139 185 143 199 126L190 110Q181 114 173 105L163 100"/>
        <g transform="translate(80 7) scale(.94) rotate(5 64 70)">
          ${head}
        </g>
        <g>
          <path stroke-width="14" d="M183 96l24 41"/>
          <path stroke="#d68a4c" stroke-width="6" d="M181 97l26 40"/>
          <g transform="translate(167 76) scale(.89) translate(-158 -78)">
            <circle cx="158" cy="78" r="29" fill="#87c3d0" fill-opacity=".19" stroke="#37312e" stroke-width="8"/>
            <circle cx="158" cy="78" r="29" stroke="#f8ad45" stroke-width="2.6"/>
            <path d="M138 71Q141 62 149 59M156 57h.5" stroke="#fff" stroke-width="4"/>
            <path stroke="#fff" stroke-width="2.7" d="M179 84q-1 5-5 8"/>
          </g>
        </g>
        <path fill="#fff4e5" d="M174 122C173 117 180 108 188 106C196 103 200 106 200 111Q205 112 204 118Q206 124 198 129C193 133 182 135 177 130"/>
        <path stroke-width="2.6" d="M200 111q-3 0-5 3M204 118q-3 0-5 3"/>
      </g>
      <g class="puzzle" stroke="var(--cat-question)" stroke-width="4.6">
        <path d="M205 28C204 16 225 16 224 28C224 36 214 36 214 43"/>
        <circle fill="var(--cat-question)" stroke="none" cx="214" cy="52" r="2.9"/>
      </g>`;

    const folderCat = (head) => `
      <defs>
        <filter id="cat-pencil" x="-16%" y="-18%" width="132%" height="136%" color-interpolation-filters="sRGB">
          <feTurbulence baseFrequency=".64" numOctaves="3" seed="32" result="noise" type="fractalNoise"/>
          <feDisplacementMap in="SourceGraphic" in2="noise" scale="2.3" xChannelSelector="R" yChannelSelector="G" result="print"/>
          <feColorMatrix in="noise" type="saturate" values="0" result="dust"/>
          <feComposite in="dust" in2="print" operator="in" result="grit"/>
          <feComponentTransfer in="grit" result="paper">
            <feFuncA type="linear" slope=".23"/>
          </feComponentTransfer>
          <feBlend in="paper" in2="print" mode="soft-light"/>
        </filter>
      </defs>
      <g filter="url(#cat-pencil)">
        <g class="tail">
          <path fill="#fff4e5" d="M162 121C188 131 205 119 201 98C199 90 193 85 199 80C205 75 212 80 216 90C227 126 202 149 160 140Z"/>
          <path fill="#ff8b16" stroke="none" d="M201 105C202 95 192 86 199 80C204 76 211 80 215 90L217 98Q209 102 201 105Z"/>
          <path fill="#37312e" stroke="none" d="M199 115Q205 118 216 117Q215 125 207 131Q200 129 192 123Z"/>
          <path d="M162 121C188 131 205 119 201 98C199 90 193 85 199 80C205 75 212 80 216 90C227 126 202 149 160 140"/>
        </g>
        <path fill="#efad58" d="M45 132L36 63Q35 54 43 54L78 54Q83 54 88 61L92 67L178 65Q186 65 184 75L178 139Z"/>
        <g class="paper">
          <path fill="#fffdfa" d="M65 92L62 68L171 51Q178 50 179 56L183 91"/>
          <path stroke="#d7c5ad" stroke-width="2.4" d="M154 64l16-3M155 72l16-3"/>
        </g>
        <g transform="translate(57 -3) scale(.86) rotate(3 64 70)">
          ${head}
        </g>
        <g>
          <path fill="#ffda96" d="M42 78Q72 82 123 80L183 82C190 82 194 84 192 92L184 139Q183 146 176 146Q111 148 55 145Q49 145 48 138L36 86Q34 77 42 78Z"/>
          <path stroke="#ffeabd" stroke-width="3" d="M44 91l7 36m1 6 .5 2"/>
          <path stroke="#ecab58" stroke-width="2.5" d="M65 141q54 2 106 1"/>
          <g transform="rotate(-5 115 114)">
            <rect x="94" y="101" width="42" height="28" rx="7" fill="#fff4df" stroke="#df9e49" stroke-width="1.7"/>
            <g transform="translate(105 105) scale(.82)" fill="#ce7732" stroke="none">
              ${PAW_SVG_INNER}
            </g>
          </g>
        </g>
        <g transform="translate(79 83) rotate(-5)">
          <path fill="#fff4e5" d="M-12 0C-12-8-7-12 0-12C8-12 13-7 13 0C13 6 9 8 1 8C-6 8-12 6-12 0Z"/>
          <path stroke-width="2" d="M-4 7q-1-3 0-5M3.5 7q-1-3 0-5"/>
        </g>
        <g transform="translate(147 83) rotate(9)">
          <g class="wave">
            <path fill="#fff4e5" d="M-12 0C-12-8-7-12 0-12C8-12 13-7 13 0C13 6 9 8 1 8C-6 8-12 6-12 0Z"/>
            <path stroke-width="2" d="M-4 7q-1-3 0-5M3.5 7q-1-3 0-5"/>
          </g>
        </g>
        <g transform="translate(195 36) scale(1.06)">
          <path class="twinkle" d="M0-9Q1-1 7 0Q1 1 0 9Q-1 1-7 0Q-1-1 0-9Z" fill="#ffad42" stroke="var(--cat-star-edge)" stroke-width="1.75"/>
        </g>
        <g transform="translate(206 52) scale(0.49)">
          <path class="twinkle" d="M0-9Q1-1 7 0Q1 1 0 9Q-1 1-7 0Q-1-1 0-9Z" fill="#ffad42" stroke="var(--cat-star-edge)" stroke-width="1.75"/>
        </g>
        <g class="twinkle" stroke="var(--cat-pencil)" stroke-width="2.6">
          <path d="M43 26l6 7m-17 3 10 4"/>
        </g>
      </g>`;

    customElements.define("calico-cat", class extends HTMLElement {
      connectedCallback() {
        if (this.firstElementChild) return;
        const search = this.getAttribute("pose") === "search";
        const button = document.createElement("button");
        button.type = "button";
        const label = search ? "projects.searchCat" : "nc.welcomeCat";
        button.dataset.i18nAria = button.dataset.i18nTitle = label;
        button.title = tx(label, search ? "让三花用放大镜找一找" : "和文件夹里的三花打个招呼");
        button.setAttribute("aria-label", button.title);
        const head = catHead(search);
        button.innerHTML = `<svg viewBox="0 0 240 164" aria-hidden="true">
          <ellipse fill="var(--cat-shade)" stroke="none" cx="119" cy="148" rx="${search ? 91 : 80}" ry="6"/>
          <path stroke="var(--cat-pencil)" stroke-width="2.5" d="M24 145h22m-35 0h4m175 0h18m8 0h5"/>
          ${search ? searchCat(head) : folderCat(head)}
        </svg>`;
        // A tap shouldn't move the caret out of the draft or the search field.
        button.addEventListener("pointerdown", (e) => { if (e.button === 0) e.preventDefault(); });
        let play = 0;
        button.addEventListener("click", async () => {
          const current = ++play;
          if (button.classList.contains("playing")) {
            button.classList.remove("playing");
            void button.offsetWidth;
          }
          button.classList.add("playing");
          // Hiding the view cancels the animations. Only the latest tap may reset the pose.
          const motions = button.getAnimations({ subtree: true }).filter((a) => a.animationName);
          await Promise.allSettled(motions.map((a) => a.finished));
          if (current === play) button.classList.remove("playing");
        });
        this.append(button);
      }
    });
  }
