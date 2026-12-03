// ダッシュボードのレーン: カードを別のレーンへドラッグ&ドロップすると、隠しフォーム(#dndform)で /task-status へ送る。
// 書き込みはボタンと同じ道(CSRF・検査・認可はサーバー側)。ボタンはそのまま残す(キーボード・タッチ用)。
(function () {
  "use strict";
  var form = document.getElementById("dndform");
  if (!form) return;
  var dragged = null;
  function lanes() { return document.querySelectorAll(".lane[data-to]"); }
  function clear() {
    var ls = lanes();
    for (var i = 0; i < ls.length; i++) ls[i].classList.remove("over");
  }
  document.addEventListener("dragstart", function (e) {
    var card = e.target.closest && e.target.closest(".tcard[data-id]");
    if (!card) return;
    dragged = card;
    card.classList.add("dragging");
    document.body.classList.add("dnd");
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData("text/plain", card.getAttribute("data-id"));
  });
  document.addEventListener("dragend", function () {
    if (dragged) dragged.classList.remove("dragging");
    dragged = null;
    document.body.classList.remove("dnd");
    clear();
  });
  function target(e) {
    var lane = e.target.closest && e.target.closest(".lane[data-to]");
    if (!lane || !dragged || lane.getAttribute("data-to") === dragged.getAttribute("data-status")) return null;
    return lane;
  }
  document.addEventListener("dragover", function (e) {
    var lane = target(e);
    if (!lane) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "move";
    if (!lane.classList.contains("over")) { clear(); lane.classList.add("over"); }
  });
  document.addEventListener("dragleave", function (e) {
    var lane = e.target.closest && e.target.closest(".lane[data-to]");
    if (lane && !lane.contains(e.relatedTarget)) lane.classList.remove("over");
  });
  document.addEventListener("drop", function (e) {
    var lane = target(e);
    if (!lane) return;
    e.preventDefault();
    form.elements.id.value = dragged.getAttribute("data-id");
    form.elements.status.value = lane.getAttribute("data-to");
    dragged.classList.add("moving");
    form.submit();
  });
})();
