// Makes the workspace selector searchable and keyboard-driven. Without it the
// selector is still a native disclosure of plain links.
"use strict";
(function () {
  var scope = document.getElementById("scope");
  if (!scope) return;

  var summary = scope.querySelector("summary");
  var search = scope.querySelector(".field input");
  var listbox = scope.querySelector("#scope-list");
  var options = Array.prototype.slice.call(listbox.querySelectorAll(".scope-opt"));
  var separator = scope.querySelector("#scope-list .scope-sep");
  var none = scope.querySelector(".scope-none");
  var hl = -1;

  search.parentNode.hidden = false;

  // With the script, the search field drives the links as a combobox.
  search.setAttribute("role", "combobox");
  search.setAttribute("aria-autocomplete", "list");
  search.setAttribute("aria-expanded", "true");
  listbox.setAttribute("role", "listbox");
  Array.prototype.forEach.call(listbox.children, function (li) { li.setAttribute("role", "presentation"); });
  options.forEach(function (o, i) {
    o.id = "scope-opt-" + i;
    o.setAttribute("role", "option");
    o.setAttribute("aria-selected", "false");
  });

  function shown() {
    return options.filter(function (o) { return !o.parentNode.hidden; });
  }

  function highlight(i) {
    var list = shown();
    options.forEach(function (o) {
      o.classList.remove("hl");
      o.setAttribute("aria-selected", "false");
    });
    hl = list.length ? (i + list.length) % list.length : -1;
    if (hl >= 0) {
      list[hl].classList.add("hl");
      list[hl].setAttribute("aria-selected", "true");
      list[hl].scrollIntoView({ block: "nearest" });
      search.setAttribute("aria-activedescendant", list[hl].id);
    } else {
      search.removeAttribute("aria-activedescendant");
    }
  }

  function filter() {
    var q = search.value.trim().toLocaleLowerCase("fr");
    options.forEach(function (o) {
      o.parentNode.hidden = q !== "" && o.textContent.toLocaleLowerCase("fr").indexOf(q) < 0;
    });
    if (separator) separator.hidden = q !== "";
    none.hidden = shown().length > 0;
  }

  scope.addEventListener("toggle", function () {
    if (!scope.open) {
      search.value = "";
      return;
    }
    filter();
    highlight(search.value ? 0 : Math.max(0, shown().indexOf(scope.querySelector(".scope-opt.on"))));
    search.focus();
  });

  search.addEventListener("input", function () {
    filter();
    highlight(0);
  });

  search.addEventListener("keydown", function (e) {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      highlight(hl + (e.key === "ArrowDown" ? 1 : -1));
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (hl >= 0) shown()[hl].click();
    }
  });

  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape") return;
    if (scope.open) {
      scope.open = false;
      summary.focus();
    } else if (location.hash === "#menu") {
      location.hash = "";
    }
  });

  // Closing the mobile drawer hides it, so focus goes back to its opener.
  var menuButton = document.querySelector(".menu-btn");
  window.addEventListener("hashchange", function (e) {
    if (menuButton && /#menu$/.test(e.oldURL) && location.hash !== "#menu") menuButton.focus();
  });

  document.addEventListener("click", function (e) {
    if (scope.open && !scope.contains(e.target)) scope.open = false;
  });
})();
