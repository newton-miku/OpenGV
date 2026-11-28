// Entire fixture is geometric data, not an image/video captured from a device.
export const WIDTH = 128, HEIGHT = 96, FPS = 15;

// Annex B SPS: constrained baseline (42c0), level 3.0, POC type 2,
// 8 x 6 progressive macroblocks, no cropping; limited-range SMPTE 170M
// (BT.601 coefficients) in the VUI. PPS: CAVLC, one slice group.
export const codecConfig = Buffer.from('000000016742c01edc20da6a0c0c0c040000000168ce3c80', 'hex');

// I_PCM is a standard H.264 I-slice macroblock. Write the samples, rather
// than bundling opaque encoder output or choosing a codec/driver at runtime.
// Each row is Y, Cb, Cr (4:2:0); row-major quadrants are red/green/blue/yellow.
const yuv = [[81, 90, 240], [145, 54, 34], [41, 240, 110], [210, 16, 146]];
const rgb = [[255, 0, 0], [0, 255, 0], [0, 0, 255], [255, 255, 0]];

function pcmPicture(id) {
  // ue(0) first_mb, ue(7) I-only slices, ue(0) PPS, 4-bit frame_num=0,
  // ue(id) idr_pic_id; marking=00, se(0) QP, ue(1) disables deblocking.
  // Then ue(25) = I_PCM for the first MB and pcm_alignment_zero_bits.
  const first = Buffer.from(id === 0 ? '00000001658884a0d0' : '000000016588822834', 'hex');
  const nextMB = Buffer.from('0d00', 'hex'); // byte-aligned ue(25) + padding
  const parts = [first];
  for (let y = 0; y < HEIGHT; y += 16) {
    for (let x = 0; x < WIDTH; x += 16) {
      if (x || y) parts.push(nextMB);
      const [luma, cb, cr] = yuv[(y >= HEIGHT / 2 ? 2 : 0) + (x >= WIDTH / 2 ? 1 : 0)];
      parts.push(Buffer.alloc(256, luma), Buffer.alloc(64, cb), Buffer.alloc(64, cr));
    }
  }
  // This fixed palette and MB prefix never form 00 00 {00,01,02,03} inside
  // a NAL, so there are no emulation-prevention bytes to insert.
  parts.push(Buffer.from([0x80])); // rbsp_trailing_bits
  return Buffer.concat(parts);
}

const pictures = [pcmPicture(0), pcmPicture(1)];
// Alternate idr_pic_id so consecutive key pictures are distinct access units.
export function idrForFrame(index) { return pictures[index & 1]; }

export function matchesPattern(probes) {
  if (!Array.isArray(probes) || probes.length !== 4) return false;
  return rgb.every((expected, i) => Array.isArray(probes[i]) && probes[i].length === 3 &&
    expected.every((v, k) => Number.isInteger(probes[i][k]) && probes[i][k] >= 0 && probes[i][k] <= 255 &&
      Math.abs(probes[i][k] - v) <= 18));
}
