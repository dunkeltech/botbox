// Injected with page.addInitScript. Headless Chromium draws no pointer, so the
// recording gets a custom one. A CSS transition smooths Playwright's stepped
// mouse moves, and every click leaves a short ripple.
(() => {
  if (window.__screencastCursor) return;
  window.__screencastCursor = true;

  const install = () => {
    const style = document.createElement('style');
    style.textContent = `
      #__sc-cursor{position:fixed;left:0;top:0;z-index:2147483647;pointer-events:none;
        transform:translate3d(-80px,-80px,0);transition:transform 110ms cubic-bezier(.22,.61,.36,1);will-change:transform}
      #__sc-cursor svg{display:block;transform-origin:3px 2px;transition:transform 120ms ease-out;
        filter:drop-shadow(0 2px 4px rgba(0,0,0,.35))}
      #__sc-cursor.down svg{transform:scale(.86)}
      .__sc-ripple{position:fixed;left:0;top:0;width:40px;height:40px;margin:-20px 0 0 -20px;border-radius:50%;
        z-index:2147483646;pointer-events:none;border:2px solid rgba(94,171,96,.95);background:rgba(94,171,96,.18)}
    `;
    document.documentElement.appendChild(style);

    const cursor = document.createElement('div');
    cursor.id = '__sc-cursor';
    cursor.innerHTML =
      '<svg width="22" height="26" viewBox="0 0 22 26"><path d="M3 2 L3 20.5 L7.6 16.4 L10.8 23.6 L14 22.2 L10.9 15.2 L17 15.2 Z" ' +
      'fill="#0b0f17" stroke="#ffffff" stroke-width="1.6" stroke-linejoin="round"/></svg>';
    document.documentElement.appendChild(cursor);

    const move = (e) => {
      cursor.style.transform = `translate3d(${e.clientX - 3}px,${e.clientY - 2}px,0)`;
    };
    // Capture phase, so noVNC and other widgets that stop propagation still move the cursor.
    document.addEventListener('mousemove', move, true);
    document.addEventListener('pointermove', move, true);
    document.addEventListener('mousedown', (e) => {
      cursor.classList.add('down');
      const ripple = document.createElement('div');
      ripple.className = '__sc-ripple';
      ripple.style.transform = `translate(${e.clientX}px,${e.clientY}px)`;
      document.documentElement.appendChild(ripple);
      ripple
        .animate(
          [
            { transform: `translate(${e.clientX}px,${e.clientY}px) scale(.3)`, opacity: 0.9 },
            { transform: `translate(${e.clientX}px,${e.clientY}px) scale(1.6)`, opacity: 0 },
          ],
          { duration: 520, easing: 'cubic-bezier(.22,.61,.36,1)' },
        )
        .finished.then(() => ripple.remove());
    }, true);
    document.addEventListener('mouseup', () => cursor.classList.remove('down'), true);
  };

  // Wait for the parser: nodes added before <head> exists end up in odd places.
  if (document.readyState !== 'loading') install();
  else document.addEventListener('DOMContentLoaded', install, { once: true });
})();
