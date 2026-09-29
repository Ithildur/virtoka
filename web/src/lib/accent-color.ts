export type RGB = [number, number, number];

function linearChannel(channel: number) {
  const value = channel / 255;
  return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
}

function luminance(color: RGB) {
  return 0.2126 * linearChannel(color[0]) + 0.7152 * linearChannel(color[1]) + 0.0722 * linearChannel(color[2]);
}

export function accentForeground(color: RGB): "#000" | "#fff" {
  const light = luminance(color);
  return (light + 0.05) / 0.05 >= 1.05 / (light + 0.05) ? "#000" : "#fff";
}

// Dark accent text covers neutral surfaces through --surface-tertiary (#303030).
// Keep already-readable colors; otherwise raise OKLCH lightness at the same hue.
export function darkAccentText(color: RGB): RGB {
  const minimumLuminance = 4.65 * (linearChannel(48) + 0.05) - 0.05;
  if (luminance(color) >= minimumLuminance) return color;

  const [lightness, a, b] = toOKLab(color);
  // Search 0.01% steps toward white. Test rounded RGB, which is what CSS receives.
  let low = 0;
  let high = 10_000;
  let result: RGB = [255, 255, 255];
  while (high - low > 1) {
    const step = Math.floor((low + high) / 2);
    const candidate = toRGB(lightness + (1 - lightness) * step / 10_000, a, b);
    if (luminance(candidate) >= minimumLuminance) {
      high = step;
      result = candidate;
    } else {
      low = step;
    }
  }
  return result;
}

// OKLab conversion: https://www.w3.org/TR/css-color-4/#color-conversion-code
function toOKLab(color: RGB): [number, number, number] {
  const [r, g, b] = color.map(linearChannel);
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [
    0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s,
  ];
}

function toLinearRGB(lightness: number, a: number, b: number): RGB {
  const l = (lightness + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (lightness - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (lightness - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
}

function toRGB(lightness: number, a: number, b: number): RGB {
  let linear = toLinearRGB(lightness, a, b);
  if (linear.some(channel => channel < 0 || channel > 1)) {
    // Reduce chroma only when necessary to fit sRGB; never clip hue by channel.
    let low = 0;
    let high = 1;
    for (let step = 0; step < 32; step++) {
      const scale = (low + high) / 2;
      const candidate = toLinearRGB(lightness, a * scale, b * scale);
      if (candidate.every(channel => channel >= 0 && channel <= 1)) low = scale;
      else high = scale;
    }
    linear = toLinearRGB(lightness, a * low, b * low);
  }
  return linear.map(channel => Math.round(255 * (channel <= 0.0031308
    ? 12.92 * channel : 1.055 * channel ** (1 / 2.4) - 0.055))) as RGB;
}
