// Unit checks for SiteMap mode selection, package style merging, label normalization, and URL allowlist.
// Run (from web/): node dev/site-map-style.test.mjs
import assert from 'node:assert/strict'
import {
  buildPackageStyle,
  isAllowedAssetURL,
  resolveLocalStyleURLs,
  selectSiteMapMode,
  styleIsLocalOnly,
} from '../src/lib/mapPackage.ts'

// 1. Mode selection: unattached stays basemap-2d regardless of tilt; attached switches 2d/3d.
assert.equal(selectSiteMapMode(false, false), 'basemap-2d')
assert.equal(selectSiteMapMode(false, true), 'basemap-2d')
assert.equal(selectSiteMapMode(true, false), 'package-2d')
assert.equal(selectSiteMapMode(true, true), 'package-3d')

// 2. Signed Indonesia package style already defines `buildings-3d`: must NOT duplicate layer ID.
{
  const packageServerStyle = {
    version: 8,
    sources: { basemap: { type: 'vector', url: 'pmtiles:///v1/maps/tiles.pmtiles' } },
    glyphs: '/v1/maps/glyphs/{fontstack}/{range}.pbf',
    layers: [
      { id: 'earth', type: 'fill', source: 'basemap', 'source-layer': 'earth' },
      { id: 'buildings', type: 'fill', source: 'basemap', 'source-layer': 'buildings' },
      {
        id: 'buildings-3d',
        type: 'fill-extrusion',
        source: 'basemap',
        'source-layer': 'buildings',
        minzoom: 15,
        paint: { 'fill-extrusion-height': ['coalesce', ['get', 'height'], 3] },
      },
    ],
  }
  const built = buildPackageStyle(packageServerStyle, '#E9EEF1', true)
  const extrusionLayers = built.layers.filter((l) => l.id === 'buildings-3d')
  assert.equal(extrusionLayers.length, 1, 'must not emit duplicate buildings-3d layer')
  assert.equal(extrusionLayers[0]['source-layer'], 'buildings', 'must keep package buildings source-layer')
  assert.equal(built.layers[0].id, 'backdrop')

  // When has_buildings=false, fill-extrusion is omitted.
  const withoutBuildings = buildPackageStyle(packageServerStyle, '#E9EEF1', false)
  assert.equal(withoutBuildings.layers.filter((l) => l.type === 'fill-extrusion').length, 0)
}

// 3. Minimal style without buildings-3d gets the default extrusion layer when withBuildings=true.
{
  const minimalStyle = {
    version: 8,
    sources: { basemap: { type: 'vector', url: 'pmtiles:///v1/maps/tiles.pmtiles' } },
    layers: [{ id: 'landcover', type: 'fill', source: 'basemap', 'source-layer': 'landcover' }],
  }
  const built = buildPackageStyle(minimalStyle, '#0E1012', true)
  const extrusion = built.layers.filter((l) => l.id === 'buildings-3d')
  assert.equal(extrusion.length, 1)
  assert.equal(extrusion[0]['source-layer'], 'building')
}

// 4. Collapsed multiline label expressions (where pgf:name/name:en became `name`) normalize to single label.
{
  const collapsedExpr = [
    'case',
    ['all', ['any', ['has', 'name'], ['has', 'name']], ['!', ['any', ['has', 'name2'], ['has', 'name']]]],
    ['get', 'name'],
    ['format', ['get', 'name'], {}, '\n', {}, ['get', 'name'], {}],
  ]
  const styleWithCollapsedLabels = {
    version: 8,
    sources: { basemap: { type: 'vector', url: 'pmtiles:///v1/maps/tiles.pmtiles' } },
    layers: [
      { id: 'places_locality', type: 'symbol', source: 'basemap', 'source-layer': 'places', layout: { 'text-field': collapsedExpr } },
      { id: 'places_region', type: 'symbol', source: 'basemap', 'source-layer': 'places', layout: { 'text-field': ['step', ['zoom'], ['get', 'name'], 6, collapsedExpr] } },
      { id: 'address_label', type: 'symbol', source: 'basemap', 'source-layer': 'buildings', layout: { 'text-field': ['get', 'addr_housenumber'] } },
    ],
  }
  const built = buildPackageStyle(styleWithCollapsedLabels, '#E9EEF1', false)
  const locality = built.layers.find((l) => l.id === 'places_locality')
  const region = built.layers.find((l) => l.id === 'places_region')
  const addr = built.layers.find((l) => l.id === 'address_label')
  assert.deepEqual(locality.layout['text-field'], ['coalesce', ['get', 'name'], ['get', 'name2'], ['get', 'name3']])
  assert.deepEqual(region.layout['text-field'], ['step', ['zoom'], ['get', 'name'], 6, ['coalesce', ['get', 'name'], ['get', 'name2'], ['get', 'name3']]])
  assert.deepEqual(addr.layout['text-field'], ['get', 'addr_housenumber'])
}

// 5. Local URL allowlist & cross-origin ?api= resolution.
assert.equal(isAllowedAssetURL('pmtiles:///v1/maps/tiles.pmtiles'), true)
assert.equal(isAllowedAssetURL('/v1/maps/glyphs/{fontstack}/{range}.pbf'), true)
assert.equal(isAllowedAssetURL('pmtiles://evil.example/v1/maps/tiles.pmtiles'), false)
assert.equal(isAllowedAssetURL('https://evil.example/style.json'), false)
assert.equal(isAllowedAssetURL('/v1/maps/../devices/x'), false)

const style = {
  version: 8,
  sources: { basemap: { type: 'vector', url: 'pmtiles:///v1/maps/tiles.pmtiles' } },
  glyphs: '/v1/maps/glyphs/{fontstack}/{range}.pbf',
  layers: [],
}
assert.equal(styleIsLocalOnly(style), true)
const resolved = resolveLocalStyleURLs(style, 'http://127.0.0.1:8080')
assert.equal(resolved.glyphs, 'http://127.0.0.1:8080/v1/maps/glyphs/{fontstack}/{range}.pbf')
assert.equal(resolved.sources.basemap.url, 'pmtiles:///v1/maps/tiles.pmtiles')

console.log('ok: site map style and mode selection')
