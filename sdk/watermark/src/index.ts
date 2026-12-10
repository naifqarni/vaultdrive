// vaultdrive watermark SDK, version 1. See README.md and docs/watermark.md.
//
//   const wm = await client.get({ volumeId, linkId });
//   if (wm.applies('preview')) mountOverlay(el, wm.lines(name), wm.policy, { screen: true, print: wm.applies('print') });
//   const out = await stampForDownload(wm, bytes, mimeType, name);
//   client.report(item, 'download', out.watermarked);

export * from './core.ts';
export * from './client.ts';
export { drawWatermark, measureBlock, stampScale } from './draw.ts';
export { canStampImage, rasterizeWatermark, stampImage, STAMPABLE_IMAGES } from './image.ts';
export { stampPdf } from './pdf.ts';
export { mountOverlay, mountSample, type Overlay, type OverlayOptions } from './dom.ts';
export { stampFile, canStamp, type StampResult } from './stamp.ts';
