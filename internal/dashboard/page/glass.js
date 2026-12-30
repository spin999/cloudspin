// Liquid glass: the edge of a control bends what is behind it, like a thick lens. Only
// Chromium can use an SVG filter on a backdrop. Other browsers keep the plain blur of
// style.css.

const SVG = "http://www.w3.org/2000/svg";
const EDGE = 16; // How far the bend reaches inwards, in pixels.
const STRENGTH = 44;
const canBend = navigator.userAgentData?.brands.some((b) => b.brand === "Chromium");
let filters, count = 0;

function node(name, attributes, parent) {
  const made = document.createElementNS(SVG, name);
  for (const [key, value] of Object.entries(attributes)) made.setAttribute(key, value);
  parent?.append(made);
  return made;
}

// lens draws the direction and strength of the bend for each pixel: red is horizontal,
// green is vertical, and the middle value leaves the pixel where it is.
function lens(width, height, radius) {
  const canvas = Object.assign(document.createElement("canvas"), { width, height });
  const context = canvas.getContext("2d");
  const image = context.createImageData(width, height);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const fromX = x + 0.5 - width / 2, fromY = y + 0.5 - height / 2;
      const cornerX = Math.abs(fromX) - (width / 2 - radius), cornerY = Math.abs(fromY) - (height / 2 - radius);
      let outX = 0, outY = 0, depth;
      if (cornerX > 0 && cornerY > 0) {
        const length = Math.hypot(cornerX, cornerY) || 1;
        [outX, outY, depth] = [cornerX / length, cornerY / length, radius - length];
      } else if (cornerX > cornerY) [outX, depth] = [1, radius - cornerX];
      else [outY, depth] = [1, radius - cornerY];
      const bend = Math.max(0, 1 - Math.max(0, depth) / EDGE) ** 2;
      const at = (y * width + x) * 4;
      image.data[at] = 128 - 127 * bend * outX * Math.sign(fromX);
      image.data[at + 1] = 128 - 127 * bend * outY * Math.sign(fromY);
      image.data[at + 2] = 128;
      image.data[at + 3] = 255;
    }
  }
  context.putImageData(image, 0, 0);
  return canvas.toDataURL();
}

function bend(element) {
  const width = Math.round(element.offsetWidth), height = Math.round(element.offsetHeight);
  if (!width || !height || element.dataset.lens === `${width}x${height}`) return;
  element.dataset.lens = `${width}x${height}`;
  const radius = Math.min(parseFloat(getComputedStyle(element).borderTopLeftRadius) || 0, width / 2, height / 2);
  element.lensFilter?.remove();
  const id = `lens-${++count}`;
  const filter = node("filter", { id, "color-interpolation-filters": "sRGB", filterUnits: "userSpaceOnUse", x: 0, y: 0, width, height }, filters);
  node("feImage", { href: lens(width, height, radius), x: 0, y: 0, width, height, result: "lens" }, filter);
  node("feDisplacementMap", { in: "SourceGraphic", in2: "lens", scale: STRENGTH, xChannelSelector: "R", yChannelSelector: "G" }, filter);
  element.lensFilter = filter;
  element.style.backdropFilter = `url(#${id}) blur(3px) saturate(1.6)`;
}

export function startGlass() {
  if (!canBend || matchMedia("(prefers-reduced-transparency: reduce)").matches) return;
  filters = node("svg", { width: 0, height: 0, "aria-hidden": "true", class: "sr" }, document.body);
  const sizes = new ResizeObserver((entries) => entries.forEach((entry) => bend(entry.target)));
  document.querySelectorAll(".glass").forEach((element) => sizes.observe(element));
}
