// The chart of the working time after each stage, for this deployment and the usual one.

const SVG = "http://www.w3.org/2000/svg";
const HEIGHT = 190, TOP = 26, BOTTOM = 6;

function node(name, attributes, parent, text) {
  const made = document.createElementNS(SVG, name);
  for (const [key, value] of Object.entries(attributes)) made.setAttribute(key, value);
  if (text !== undefined) made.textContent = text;
  parent?.append(made);
  return made;
}

// curve connects the points smoothly, without ever going down between two of them.
function curve(points) {
  const slopes = points.slice(1).map(([x, y], i) => (y - points[i][1]) / (x - points[i][0]));
  const tangents = points.map((_, i) => {
    const before = slopes[i - 1] ?? slopes[i], after = slopes[i] ?? slopes[i - 1];
    return before * after <= 0 ? 0 : (2 * before * after) / (before + after);
  });
  return points.slice(1).reduce((path, [x, y], i) => {
    const [fromX, fromY] = points[i], third = (x - fromX) / 3;
    return `${path}C${fromX + third},${fromY + third * tangents[i]} ${x - third},${y - third * tangents[i + 1]} ${x},${y}`;
  }, `M${points[0]}`);
}

export class StageChart {
  constructor(figure, duration) {
    this.figure = figure;
    this.duration = duration;
    this.data = { names: [], own: [], usual: [] };
    this.hovered = -1;
    new ResizeObserver(() => this.draw()).observe(figure);
    figure.addEventListener("pointermove", (event) => {
      const box = figure.getBoundingClientRect();
      const count = this.data.names.length;
      this.hovered = Math.min(count - 1, Math.max(0, Math.floor(((event.clientX - box.left) / box.width) * count)));
      this.draw();
    });
    figure.addEventListener("pointerleave", () => {
      this.hovered = -1;
      this.draw();
    });
  }

  // show takes the milliseconds after each stage. own may end early, and still grows while
  // the deployment is running.
  show(names, own, usual, running) {
    this.data = { names, own, usual, running };
    this.draw();
  }

  draw() {
    const { names, own, usual, running } = this.data;
    const width = this.figure.clientWidth;
    if (!width || !names.length) return;
    const most = Math.max(1000, ...own, ...usual) * 1.04;
    const x = (i) => ((i + 1) / names.length) * width - (i === names.length - 1 ? 5 : 4);
    const y = (value) => HEIGHT - BOTTOM - (value / most) * (HEIGHT - TOP - BOTTOM);
    const points = (values) => [[0, y(0)], ...values.map((value, i) => [x(i), y(value)])];

    const svg = node("svg", { viewBox: `0 0 ${width} ${HEIGHT}`, width, height: HEIGHT });
    const definitions = node("defs", {}, svg);
    for (const name of ["own", "usual"]) {
      const pattern = node("pattern", { id: `lines-${name}`, width: 6, height: 6, patternUnits: "userSpaceOnUse" }, definitions);
      node("path", { d: "M.5 0V6", class: `hatch ${name}` }, pattern);
    }
    for (const [name, values] of [["usual", usual], ["own", own]]) {
      if (!values.length) continue;
      const line = curve(points(values));
      node("path", { d: `${line}V${HEIGHT - BOTTOM}H0Z`, fill: `url(#lines-${name})`, class: "area" }, svg);
      node("path", { d: line, class: `line ${name}` }, svg);
    }
    node("path", { d: `M0 ${HEIGHT - BOTTOM}H${width}`, class: "axis" }, svg);
    if (own.length) {
      const last = own.length - 1;
      node("circle", { cx: x(last), cy: y(own[last]), r: 5, class: running ? "dot now" : "dot own" }, svg);
    }
    const i = this.hovered;
    if (i >= 0) {
      node("path", { d: `M${x(i)} ${TOP - 10}V${HEIGHT - BOTTOM}`, class: "cross" }, svg);
      for (const [name, values] of [["usual", usual], ["own", own]]) {
        if (values[i] !== undefined) node("circle", { cx: x(i), cy: y(values[i]), r: 5, class: `dot ${name}` }, svg);
      }
    }
    this.figure.replaceChildren(svg);
    if (i >= 0) this.figure.append(this.tip(i, x(i), width));
  }

  tip(i, x, width) {
    const { names, own, usual } = this.data;
    const tip = document.createElement("div");
    tip.className = x > width / 2 ? "tip left" : "tip";
    tip.style.left = `${x}px`;
    const title = document.createElement("strong");
    title.textContent = `After ${names[i].toLowerCase()}`;
    tip.append(title);
    for (const [name, label, values] of [["this", "This deployment", own], ["usual", "Usual", usual]]) {
      if (values[i] === undefined) continue;
      const row = document.createElement("span");
      row.className = name;
      row.textContent = `${label}: ${this.duration(values[i])}`;
      tip.append(row);
    }
    if (tip.childElementCount === 1) tip.append("Not reached yet");
    return tip;
  }
}
