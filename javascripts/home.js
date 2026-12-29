// The homepage's feature tabs. The open one is kept in the URL's hash.
(function () {
  var tabs = Array.prototype.slice.call(document.querySelectorAll(".home-tabs [role=tab]"));

  function select(tab) {
    tabs.forEach(function (t) {
      var on = t === tab;
      t.setAttribute("aria-selected", on ? "true" : "false");
      t.tabIndex = on ? 0 : -1;
      document.getElementById(t.getAttribute("aria-controls")).hidden = !on;
    });
  }

  function choose(tab) {
    select(tab);
    history.replaceState(null, "", "#" + tab.dataset.feature);
  }

  function restore() {
    var open = tabs.filter(function (t) { return "#" + t.dataset.feature === location.hash; })[0];
    if (open) select(open);
  }

  tabs.forEach(function (tab, i) {
    tab.addEventListener("click", function () { choose(tab); });
    tab.addEventListener("keydown", function (e) {
      var step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
      if (!step) return;
      e.preventDefault();
      var next = tabs[(i + step + tabs.length) % tabs.length];
      next.focus();
      choose(next);
    });
  });
  window.addEventListener("hashchange", restore);
  restore();
})();
