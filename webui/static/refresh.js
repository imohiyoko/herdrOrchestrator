(function () {
  "use strict";
  var m = document.querySelector('meta[name="herdr-refresh"]');
  var sec = m ? parseInt(m.getAttribute("content"), 10) : 0;
  if (!(sec > 0)) return;
  var due = Date.now() + sec * 1000, timer = null;
  function arm() {
    clearTimeout(timer);
    if (document.hidden) return;
    timer = setTimeout(function () {
      if (document.hidden) return;
      // ドラッグの途中(ダッシュボードのレーン)は読み直さず、少し後でもう一度
      if (document.body && document.body.classList.contains("dnd")) { due = Date.now() + 5000; arm(); return; }
      location.replace(location.href);
    }, Math.max(0, due - Date.now()));
  }
  document.addEventListener("visibilitychange", arm);
  arm();
})();
