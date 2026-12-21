// Unit checks for SiteMap coordinate validation & camera selection.
// Run (from web/): node dev/site-map-camera.test.mjs
import assert from 'node:assert/strict'
import {
  clusterProjectedSites,
  DEFAULT_INDONESIA_CENTER,
  DEFAULT_INDONESIA_ZOOM,
  hasValidSiteCoords,
  sanitizeBounds,
  sanitizeCenter,
  selectSiteMapCamera,
} from '../src/lib/siteMapCamera.ts'

// Coordinate validity: null/undefined/NaN/Infinity/(0,0)/out-of-range are invalid;
// equatorial points with non-zero longitude (e.g. Pontianak) remain valid.
assert.equal(hasValidSiteCoords(null, null), false)
assert.equal(hasValidSiteCoords(undefined, undefined), false)
assert.equal(hasValidSiteCoords(Number.NaN, 112.7), false)
assert.equal(hasValidSiteCoords(-7.45, Number.POSITIVE_INFINITY), false)
assert.equal(hasValidSiteCoords(0, 0), false)
assert.equal(hasValidSiteCoords(-0, 0), false)
assert.equal(hasValidSiteCoords(-91, 112), false)
assert.equal(hasValidSiteCoords(-7, 181), false)
assert.equal(hasValidSiteCoords(0, 109.3333), true)
assert.equal(hasValidSiteCoords(-7.4478, 112.7183), true)

// Sanitize bounds/center rejects world placeholders and (0,0) origins.
assert.equal(sanitizeBounds([-180, -85, 180, 85]), null)
assert.deepEqual(sanitizeBounds([95, -11, 141, 6]), [95, -11, 141, 6])
assert.equal(sanitizeCenter([0, 0], [95, -11, 141, 6]), null)
assert.equal(sanitizeCenter([10, 10], [95, -11, 141, 6]), null)
assert.deepEqual(sanitizeCenter([118, -2.5], [95, -11, 141, 6]), [118, -2.5])

// 1. Only invalid sites (0,0 and null) -> falls back to Indonesia when header is world-wide.
{
  const plan = selectSiteMapCamera({
    sites: [
      { lat: 0, lng: 0 },
      { lat: null, lng: null },
      { lat: Number.NaN, lng: 112 },
    ],
    attached: true,
    config: { state: 'ready', min_zoom: 3, max_zoom: 14 },
    header: { minLon: -180, minLat: -85, maxLon: 180, maxLat: 85, centerLon: 0, centerLat: 0, centerZoom: 0, minZoom: 0, maxZoom: 14 },
  })
  assert.equal(plan.kind, 'center')
  assert.equal(plan.hasValidSites, false)
  assert.deepEqual(plan.center, DEFAULT_INDONESIA_CENTER)
  assert.equal(plan.zoom, DEFAULT_INDONESIA_ZOOM)
  assert.equal(plan.minZoom, 3)
}

// 2. No valid sites + regional PMTiles header bounds/center -> uses package coverage.
{
  const plan = selectSiteMapCamera({
    sites: [{ lat: 0, lng: 0 }],
    attached: true,
    config: { state: 'ready', min_zoom: 5, max_zoom: 14 },
    header: { minLon: 111.5, minLat: -8.2, maxLon: 114.0, maxLat: -6.9, centerLon: 112.7, centerLat: -7.45, centerZoom: 9, minZoom: 5, maxZoom: 14 },
  })
  assert.equal(plan.kind, 'center')
  assert.equal(plan.hasValidSites, false)
  assert.deepEqual(plan.center, [112.7, -7.45])
  assert.equal(plan.zoom, 9)
  assert.equal(plan.minZoom, 5)
}

// 3. No valid sites + regional PMTiles header bounds without centerZoom -> fits package bounds.
{
  const plan = selectSiteMapCamera({
    sites: [],
    attached: true,
    config: { state: 'ready', min_zoom: 5 },
    header: { minLon: 105, minLat: -8.5, maxLon: 115, maxLat: -5.5, centerLon: 0, centerLat: 0, centerZoom: 0, minZoom: 4 },
  })
  assert.equal(plan.kind, 'fit-package')
  assert.deepEqual(plan.bounds, [105, -8.5, 115, -5.5])
  assert.equal(plan.minZoom, 5)
}

// 4. Manifest bounds/center from /v1/maps/config override PMTiles header.
{
  const plan = selectSiteMapCamera({
    sites: [],
    attached: true,
    config: { state: 'ready', bounds: [106.6, -6.4, 107.1, -6.0], center: [106.85, -6.2], center_zoom: 11, min_zoom: 6 },
    header: { minLon: 95, minLat: -11, maxLon: 141, maxLat: 6, centerLon: 118, centerLat: -2.5, centerZoom: 4, minZoom: 3 },
  })
  assert.equal(plan.kind, 'center')
  assert.deepEqual(plan.center, [106.85, -6.2])
  assert.equal(plan.zoom, 11)
  assert.equal(plan.minZoom, 6)
}

// 5. Mix of (0,0) and valid site -> fits ONLY the valid site, never (0,0), and enforces package minZoom.
{
  const plan = selectSiteMapCamera({
    sites: [
      { lat: 0, lng: 0 },
      { lat: -7.4478, lng: 112.7183 },
    ],
    attached: true,
    config: { state: 'ready', min_zoom: 5, max_zoom: 14 },
    header: { minLon: 95, minLat: -11, maxLon: 141, maxLat: 6, minZoom: 4, maxZoom: 14 },
  })
  assert.equal(plan.kind, 'fit-sites')
  assert.equal(plan.hasValidSites, true)
  assert.deepEqual(plan.bounds, [112.7183, -7.4478, 112.7183, -7.4478])
  assert.equal(plan.minZoom, 5)
  assert.equal(plan.maxZoom, 14)
}

// 6. Pin clustering: metro-close or overlapping cards cluster; distinct non-overlapping islands stay separate.
{
  // Balikpapan & Makassar projected on the 986x380 Overview map fit-bounds view (~50px dx, ~75px dy):
  // their pin cards (~130x57 px) do not overlap vertically and must stay separate.
  const crossStrait = clusterProjectedSites([
    { site: 'Gudang Medan', x: 76, y: 120 },
    { site: 'Pabrik Jakarta', x: 233, y: 311 },
    { site: 'Depot Balikpapan', x: 425, y: 215 },
    { site: 'Cabang Makassar', x: 475, y: 290 },
    { site: 'Kantor Jayapura', x: 882, y: 241 },
  ])
  assert.equal(crossStrait.length, 5)

  // Metro-close sites (Surabaya & Sidoarjo) and overlapping cards cluster cleanly.
  const metro = clusterProjectedSites([
    { site: 'Surabaya', x: 350, y: 260 },
    { site: 'Sidoarjo', x: 352, y: 265 },
    { site: 'SideBySide', x: 440, y: 260 },
    { site: 'StackedOverlap', x: 350, y: 304 },
    { site: 'FarAway', x: 700, y: 200 },
  ])
  assert.deepEqual(metro, [
    ['Surabaya', 'Sidoarjo', 'SideBySide', 'StackedOverlap'],
    ['FarAway'],
  ])
}

console.log('ok: site map camera selection')
