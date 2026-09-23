// Closes the mobile drawer with Escape and hands focus back to its opener.
"use strict";
(function () {
  var menuButton = document.querySelector(".menu-btn");

  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape" && location.hash === "#menu") location.hash = "";
  });

  window.addEventListener("hashchange", function (e) {
    if (menuButton && /#menu$/.test(e.oldURL) && location.hash !== "#menu") menuButton.focus();
  });
})();
