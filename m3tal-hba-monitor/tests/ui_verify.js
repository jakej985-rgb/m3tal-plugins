'use strict';

const fs = require('fs');
const http = require('http');
const path = require('path');
const assert = require('assert');
const { chromium } = require('playwright');

const HTML_PATH = path.resolve(__dirname, '../ui/dist/index.html');
const SCREENSHOT_DIR = process.env.HBA_UI_SCREENSHOT_DIR || '';

function startStaticServer() {
  const html = fs.readFileSync(HTML_PATH);
  return new Promise((resolve) => {
    const server = http.createServer((req, res) => {
      if (req.url === '/' || req.url.startsWith('/?')) {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
        res.end(html);
        return;
      }
      res.writeHead(404);
      res.end('not found');
    });
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve({ server, url: `http://127.0.0.1:${addr.port}/` });
    });
  });
}

function nowISO(offsetSec = 0) {
  return new Date(Date.now() + offsetSec * 1000).toISOString();
}

function makeRichPayload(overrides = {}) {
  const ts = nowISO(overrides.ageOffsetSec || 0);
  const unixNow = Math.floor(Date.now() / 1000) + (overrides.ageOffsetSec || 0);
  const ctrlKey = 'controller:sas:56c92bf000048d31';
  const sasDevKey = 'device:wwid:5000c500a1b2c3d4';
  const sataDevKey = 'device:serial:sata-sn-12345';

  const makePhy = (idx, attached, state, invalid = 0, delta = 0, deltaState = 'ok') => ({
    key: `phy:host0:${idx}`,
    identity: {
      stable_id: `phy:56c92bf000048d31:${idx}`,
      basis: 'sas_address',
      status: 'resolved',
      correlatable: true,
      transient: [{ kind: 'sysfs_path', value: `/sys/class/sas_phy/phy-0:${idx}` }],
    },
    controller_key: ctrlKey,
    kind: 'host',
    port_key: attached ? (idx < 2 ? 'port:0:0' : 'port:0:1') : '',
    index: { value: idx, source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    phy_identifier: { value: idx, source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    sas_address: { text: '0x56c92bf000048d31', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    attached_sas_address: attached
      ? { text: idx < 2 ? '0x5000c500a1b2c3d4' : '0x50014ee000000001', source: 'sysfs:topology', observed_at: ts, availability: 'ok' }
      : { source: 'sysfs:topology', observed_at: ts, availability: 'unavailable' },
    negotiated_rate: state === 'active'
      ? { text: '6.0 Gbit', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' }
      : { source: 'sysfs:sas_phy', observed_at: ts, availability: 'unavailable' },
    invalid_dwords: { value: invalid, unit: 'count', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    disparity_errors: { value: 0, unit: 'count', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    loss_of_sync: { value: 0, unit: 'count', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    reset_problems: { value: 0, unit: 'count', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    link_failures: { value: 0, unit: 'count', source: 'sysfs:sas_phy', observed_at: ts, availability: 'ok' },
    link_state: state,
    observed_at: ts,
    availability: 'ok',
    counter_trends: {
      invalid_dwords: { delta, state: deltaState, samples: 3, coverage_seconds: 60 },
    },
  });

  const payload = {
    status: 'ok',
    timestamp: Math.floor(Date.now() / 1000),
    healthy: true,
    metrics: [
      { name: 'hba_last_collect_timestamp', value: unixNow, unit: 'seconds', category: 'hba', status: 'ok' },
      { name: 'hba_last_sample_timestamp', value: unixNow, unit: 'seconds', category: 'hba', status: 'ok' },
    ],
    tables: [],
    message: 'Discovered 1 controller and 2 HBA-attached drives.',
    telemetry: {
      sample_interval: '30s',
      sample_interval_seconds: 30,
      retention_days: 30,
      collect_smart: true,
      smart_interval: '5m',
      smart_interval_seconds: 300,
      collect_events: true,
      event_interval: '10s',
      event_interval_seconds: 10,
      alerts_enabled: true,
      alert_cooldown: '15m',
      alert_cooldown_seconds: 900,
      ui_refresh_seconds: 30,
      ui_show_empty_phys: false,
      history: { available: true, path: '/tmp/history.db', schema_version: 3, writes: 12, dropped: 0 },
      event_source: { source: 'journalctl:kernel', state: 'ok', events: 2, unclassified: 0, polled_at: ts },
      alerts: {
        rule_version: 'hba-monitor.alerts/v1',
        enabled: true,
        state: 'ok',
        active: 1,
        resolved: 1,
        suppressed: 0,
        delivery: 'm3tal.collect',
        delivery_failures: 0,
      },
      discovery: {
        timestamp: ts,
        status: 'ok',
        duration_ms: 14,
        sources: [
          { name: 'pci', state: 'ok', count: 12, duration_ms: 2 },
          { name: 'scsi_host', state: 'ok', count: 1, duration_ms: 1 },
          { name: 'sas_phy', state: 'ok', count: 8, duration_ms: 2 },
          { name: 'sas_port', state: 'ok', count: 2, duration_ms: 2 },
          { name: 'sas_device', state: 'ok', count: 2, duration_ms: 1 },
          { name: 'sas_expander', state: 'missing', count: 0, duration_ms: 0 },
          { name: 'enclosure', state: 'missing', count: 0, duration_ms: 0 },
          { name: 'block', state: 'ok', count: 3, duration_ms: 2 },
        ],
        adapters: [
          {
            pci_address: '0000:03:00.0',
            vendor_id: '1000',
            device_id: '0086',
            subsystem_vendor: '1000',
            subsystem_device: '3020',
            driver: { value: 'mpt3sas', state: 'ok' },
            family: 'SAS2308',
            model: '9207-8i',
            supported: true,
            product: { value: 'LSISAS2308', state: 'ok' },
            board_name: { value: 'LSI2308-IT', state: 'ok' },
            sas_address: { value: '0x56c92bf000048d31', state: 'ok' },
            firmware: { value: '20.00.07.00', state: 'ok' },
            phys: { value: '8', state: 'ok' },
            hosts: ['host0'],
            pcie: {
              link: {
                max_speed: { value: '8.0 GT/s', state: 'ok' },
                max_width: { value: '8', state: 'ok' },
                current_speed: { value: '5.0 GT/s', state: 'ok' },
                current_width: { value: '4', state: 'ok' },
                state: 'limited',
                detail: 'Negotiated below adapter capability.',
                changed: true,
                previous: '8.0 GT/s x8',
                changed_at: nowISO(-120),
              },
              aer: {
                correctable: { total: { value: '4', state: 'ok' }, delta: 2, delta_state: 'ok', trend: 'rising', previous_at: nowISO(-30) },
                fatal: { total: { value: '0', state: 'ok' }, delta: 0, delta_state: 'ok', trend: 'clean', previous_at: nowISO(-30) },
                nonfatal: { total: { value: '1', state: 'ok' }, delta: 0, delta_state: 'ok', trend: 'sticky', previous_at: nowISO(-30) },
                uncorrectable: { total: { value: '1', state: 'ok' }, delta: 0, delta_state: 'ok', trend: 'sticky', previous_at: nowISO(-30) },
              },
            },
          },
        ],
        topology: {
          complete: true,
          ports: [],
          phys: [],
          devices: [],
          expanders: [],
          enclosures: [],
          changes: [{ kind: 'phy_rate_changed', subject_key: 'phy:host0:0', previous: '3.0 Gbit', changed_at: nowISO(-90), detail: 'Negotiated up to 6.0 Gbit.' }],
        },
      },
      observations: {
        model_version: 'hba-monitor.observations/v1',
        identity_contract: 'm3tal.device-identity/v1',
        observed_at: ts,
        controllers: [{
          key: ctrlKey,
          identity: { stable_id: 'controller:sas:56c92bf000048d31', basis: 'sas_address', status: 'resolved', correlatable: true, transient: [{ kind: 'pci_address', value: '0000:03:00.0' }] },
          family: 'SAS2308',
          model: '9207-8i',
          supported: true,
        }],
        pcie_links: [{
          controller_key: ctrlKey,
          capability: { speed: { value: 8, unit: 'GT/s', availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, width: { value: 8, unit: 'lanes', availability: 'ok', source: 'sysfs:pcie', observed_at: ts } },
          negotiated: { speed: { value: 5, unit: 'GT/s', availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, width: { value: 4, unit: 'lanes', availability: 'ok', source: 'sysfs:pcie', observed_at: ts } },
          state: 'limited',
          changed: true,
          previous: '8.0 GT/s x8',
          changed_at: nowISO(-120),
          aer: {
            correctable: { total: { value: 4, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta: { value: 2, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta_state: 'ok', trend: 'rising' },
            fatal: { total: { value: 0, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta: { value: 0, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta_state: 'ok', trend: 'clean' },
            nonfatal: { total: { value: 1, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta: { value: 0, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta_state: 'ok', trend: 'sticky' },
            uncorrectable: { total: { value: 1, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta: { value: 0, availability: 'ok', source: 'sysfs:pcie', observed_at: ts }, delta_state: 'ok', trend: 'sticky' },
          },
        }],
        sas_ports: [
          { key: 'port:0:0', identity: { stable_id: 'port:0:0', status: 'resolved', correlatable: true, transient: [{ kind: 'sysfs_path', value: '/sys/class/sas_port/port-0:0' }] }, controller_key: ctrlKey, kind: 'host', state: 'active', phy_keys: ['phy:host0:0', 'phy:host0:1'], device_keys: [sasDevKey], sas_address: { text: '0x5000c500a1b2c3d4', availability: 'ok', source: 'sysfs:sas_port', observed_at: ts }, num_phys: { value: 2, availability: 'ok', source: 'sysfs:sas_port', observed_at: ts }, observed_at: ts, availability: 'ok' },
          { key: 'port:0:1', identity: { stable_id: 'port:0:1', status: 'resolved', correlatable: true, transient: [{ kind: 'sysfs_path', value: '/sys/class/sas_port/port-0:1' }] }, controller_key: ctrlKey, kind: 'host', state: 'active', phy_keys: ['phy:host0:2'], device_keys: [sataDevKey], sas_address: { text: '0x50014ee000000001', availability: 'ok', source: 'sysfs:sas_port', observed_at: ts }, num_phys: { value: 1, availability: 'ok', source: 'sysfs:sas_port', observed_at: ts }, observed_at: ts, availability: 'ok' },
        ],
        sas_phys: [
          makePhy(0, true, 'active', 12, 3, 'ok'),
          makePhy(1, true, 'active', 0, 0, 'ok'),
          makePhy(2, true, 'active', 0, 0, 'ok'),
          makePhy(3, false, 'unknown', 0, 0, 'baseline'),
          makePhy(4, false, 'unknown', 0, 0, 'baseline'),
          makePhy(5, false, 'unknown', 0, 0, 'baseline'),
          makePhy(6, false, 'unknown', 0, 0, 'baseline'),
          makePhy(7, false, 'unknown', 0, 0, 'baseline'),
        ],
        enclosures: [],
        storage_devices: [
          {
            key: sasDevKey,
            identity: { stable_id: sasDevKey, basis: 'wwid', status: 'resolved', correlatable: true },
            controller_key: ctrlKey,
            port_keys: ['port:0:0'],
            attachment: 'hba',
            protocol: 'sas',
            linux_path: '/dev/sdz',
            previous_linux_path: '/dev/sdb',
            path_changed: true,
            rediscovered: true,
            scsi_address: '0:0:0:0',
            vendor: { text: 'SEAGATE', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            model: { text: 'ST12000NM0027', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            serial: { text: 'SAS-SN-001', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            wwn: { text: '0x5000c500a1b2c3d4', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            sas_address: { text: '0x5000c500a1b2c3d4', availability: 'ok', source: 'sysfs:sas_device', observed_at: ts },
            capacity: { value: 12000138625024, unit: 'bytes', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            firmware: { text: '0004', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            first_seen: nowISO(-86400),
            last_seen: ts,
            health_ownership: { sas_scsi: 'm3tal-hba-monitor', ata_smart: 'not_applicable', nvme: 'not_applicable' },
            health: {
              sas_scsi: {
                availability: 'ok', status: 'degraded', source: 'smartctl:scsi', observed_at: ts,
                reason: 'uncorrected media errors reported by drive',
                temperature: { value: 38, unit: 'C', availability: 'ok', source: 'smartctl:scsi', observed_at: ts },
                media_errors: { value: 2, unit: 'count', availability: 'ok', source: 'smartctl:scsi', observed_at: ts },
                grown_defects: { value: 1, unit: 'count', availability: 'ok', source: 'smartctl:scsi', observed_at: ts },
              },
              ata_smart: { availability: 'unsupported', status: 'unsupported', source: 'm3tal-smart', observed_at: ts },
              nvme: { availability: 'unsupported', status: 'unsupported', source: 'm3tal-smart', observed_at: ts },
            },
          },
          {
            key: sataDevKey,
            identity: { stable_id: sataDevKey, basis: 'serial', status: 'resolved', correlatable: true },
            controller_key: ctrlKey,
            port_keys: ['port:0:1'],
            attachment: 'hba',
            protocol: 'sata',
            linux_path: '/dev/sdc',
            scsi_address: '0:0:1:0',
            vendor: { text: 'ATA', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            model: { text: 'WDC WD80EFZX', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            serial: { text: 'SATA-SN-12345', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            wwn: { availability: 'unavailable', source: 'sysfs:block', observed_at: ts },
            sas_address: { text: '0x50014ee000000001', availability: 'ok', source: 'sysfs:sas_device', observed_at: ts },
            capacity: { value: 8001563222016, unit: 'bytes', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            firmware: { text: '83.H0A83', availability: 'ok', source: 'sysfs:block', observed_at: ts },
            first_seen: nowISO(-43200),
            last_seen: ts,
            health_ownership: { sas_scsi: 'm3tal-hba-monitor', ata_smart: 'smart-disk', nvme: 'not_applicable' },
            health: {
              sas_scsi: { availability: 'unsupported', status: 'unsupported', source: 'smartctl:scsi', observed_at: ts, reason: 'SATA health owned by smart-disk', temperature: { availability: 'unavailable', source: 'smartctl:scsi', observed_at: ts }, media_errors: { availability: 'unavailable', source: 'smartctl:scsi', observed_at: ts }, grown_defects: { availability: 'unavailable', source: 'smartctl:scsi', observed_at: ts } },
              ata_smart: { availability: 'unsupported', status: 'unsupported', source: 'm3tal-smart', observed_at: ts },
              nvme: { availability: 'unsupported', status: 'unsupported', source: 'm3tal-smart', observed_at: ts },
            },
          },
        ],
        events: [
          { id: 'ev-1', dedupe_key: 'd1', controller_key: ctrlKey, device_key: sasDevKey, type: 'phy_transition', severity: 'warning', source: 'journalctl:kernel', message: 'phy-0:0 invalid dword burst', observed_at: nowISO(-45), evidence: ['phy_host=host0', 'phy-0:0'], availability: 'ok' },
          { id: 'ev-2', dedupe_key: 'd2', type: 'unclassified', severity: 'info', source: 'journalctl:kernel', message: 'kernel scsi bus rescan noted', observed_at: nowISO(-20), evidence: [], availability: 'ok' },
        ],
        findings: [
          {
            id: 'fd-1', domain: 'sas_phy', code: 'phy_error_burst', severity: 'warning', subject_key: ctrlKey,
            confidence: 'low', message: 'Single PHY saw rising invalid DWORDs without disconnect.',
            evidence: ['phy-0:0 invalid_dwords +3'], alternatives: ['Loose SAS cable', 'Backplane connector wear'],
            recommended_checks: ['Inspect SAS cable seating during a maintenance window', 'Monitor across subsequent passes'],
            window_start: nowISO(-120), window_end: ts, rule_version: 'hba-monitor.diagnostics/v1', observed_at: ts, availability: 'ok',
          },
        ],
        alerts: [
          {
            id: 'al-1', dedupe_key: 'ak-1', domain: 'pcie', subject_key: ctrlKey, code: 'pcie_aer_rising',
            severity: 'warning', message: 'Correctable AER errors rose by 2 on SAS2308 9207-8i.',
            first_seen: nowISO(-120), last_seen: ts, active: true, occurrences: 3, evidence: ['aer_correctable +2'], rule_version: 'hba-monitor.alerts/v1',
          },
          {
            id: 'al-2', dedupe_key: 'ak-2', domain: 'device', subject_key: sasDevKey, code: 'drive_path_changed',
            severity: 'notice', message: 'Drive moved from /dev/sdb to /dev/sdz.',
            first_seen: nowISO(-600), last_seen: nowISO(-300), active: false, resolved_at: nowISO(-240), occurrences: 1, evidence: ['/dev/sdb -> /dev/sdz'], rule_version: 'hba-monitor.alerts/v1',
          },
        ],
        health: {
          collector: { domain: 'collector', status: 'ok', availability: 'ok', summary: 'All required sources read', observed_at: ts },
          controller: { domain: 'controller', status: 'unknown', availability: 'ok', summary: '1 controller identified', observed_at: ts },
          pcie: { domain: 'pcie', status: 'degraded', availability: 'ok', summary: '1 limited link, rising correctable AER', observed_at: ts },
          sas_phy: { domain: 'sas_phy', status: 'unknown', availability: 'ok', summary: '3 active, 5 unknown', observed_at: ts },
          device: { domain: 'device', status: 'unknown', availability: 'ok', summary: '2 HBA drives discovered', observed_at: ts },
          sas_scsi: { domain: 'sas_scsi', status: 'degraded', availability: 'ok', summary: '1 SAS drive degraded', observed_at: ts },
          ata_smart: { domain: 'ata_smart', status: 'unsupported', availability: 'unsupported', summary: 'Owned by smart-disk', observed_at: ts },
          nvme: { domain: 'nvme', status: 'unsupported', availability: 'unsupported', summary: 'Owned by smart-disk', observed_at: ts },
        },
        summary: { controllers: 1, pcie_links: 1, sas_ports: 2, sas_phys: 8, enclosures: 0, storage_devices: 2, events: 2, findings: 1, alerts: 2 },
      },
    },
  };
  return payload;
}

function makeSmartDiskPayload() {
  const ts = nowISO(-10);
  return {
    telemetry: {
      smart: {
        collected_at: ts,
        drives: [{
          drive: { identity: 'ata-WDC_WD80EFZX_SATA-SN-12345', serial: 'SATA-SN-12345', protocol: 'sata' },
          status: 'warning',
          status_reason: 'Interface CRC errors detected on link',
          availability: 'ok',
          collected_at: ts,
          ata: {
            smart_passed: true,
            temperature_celsius: { value: 36, unit: 'C', availability: 'ok' },
            reallocated_sectors: { value: 0, unit: 'count', availability: 'ok' },
            pending_sectors: { value: 0, unit: 'count', availability: 'ok' },
            uncorrectable_sectors: { value: 0, unit: 'count', availability: 'ok' },
            interface_crc_errors: { value: 14, unit: 'count', availability: 'ok' },
          },
        }],
      },
    },
  };
}

async function runScenario(browser, url, name, viewport, setupRoutes, verifyFn) {
  const context = await browser.newContext({ viewport });
  const page = await context.newPage();
  const errors = [];
  const externalRequests = [];
  const actionsCalled = [];

  page.on('pageerror', (err) => errors.push(`pageerror: ${err.message}`));
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      const txt = msg.text();
      const locUrl = (msg.location() && msg.location().url) || '';
      const isExpectedSmartAbsent = txt.includes('status of 404') && locUrl.includes('/api/v2/plugins/smart-disk/collect');
      const isExpectedCollectErr = txt.includes('Failed to load resource') && name.includes('error');
      if (!isExpectedSmartAbsent && !isExpectedCollectErr) {
        errors.push(`console.error: ${txt} (${locUrl})`);
      }
    }
  });

  await page.route('**/*', (route) => {
    const reqUrl = route.request().url();
    if (!reqUrl.startsWith('http://127.0.0.1:')) {
      externalRequests.push(reqUrl);
      route.abort();
      return;
    }
    return route.continue();
  });

  await setupRoutes(page, actionsCalled);
  await page.goto(url, { waitUntil: 'networkidle' });
  await page.waitForTimeout(200);

  await verifyFn(page, actionsCalled);

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1);
  assert.strictEqual(overflow, false, `[${name}] Horizontal overflow detected at ${viewport.width}x${viewport.height}`);
  assert.strictEqual(externalRequests.length, 0, `[${name}] Unexpected external requests: ${externalRequests.join(', ')}`);
  assert.strictEqual(errors.length, 0, `[${name}] Console/page errors: ${errors.join(' | ')}`);
  await context.close();
}

async function main() {
  const { server, url } = await startStaticServer();
  const browser = await chromium.launch({ headless: true });
  try {
    // 1. Desktop rich scenario + interactive checks + screenshots
    await runScenario(browser, url, 'desktop-rich', { width: 1440, height: 900 }, async (page, actionsCalled) => {
      await page.route('**/api/v2/plugins/hba-monitor/collect', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(makeRichPayload()) }));
      await page.route('**/api/v2/plugins/smart-disk/collect', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(makeSmartDiskPayload()) }));
      await page.route('**/api/v2/plugins/hba-monitor/action', async (route) => {
        const body = JSON.parse(route.request().postData() || '{}');
        actionsCalled.push(body.action_id);
        const ts = nowISO(-300);
        if (body.action_id === 'list_pcie_history') {
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
            success: true, available: true, schema_version: 3, has_more: false,
            items: [{ pass_id: 2, observed_at: ts, pass_status: 'ok', controller_key: body.args.controller_key, link_state: 'limited', current_speed: 5, current_width: 4, aer_correctable_total: 4, aer_uncorrectable_total: 1, changed: true }],
          }) });
        } else if (body.action_id === 'list_drive_history') {
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
            success: true, available: true, schema_version: 3, has_more: false,
            items: [
              { pass_id: 2, observed_at: nowISO(-30), pass_status: 'ok', device_key: body.args.device_key, linux_path: '/dev/sdz', sas_status: 'degraded', temperature_c: 38, media_errors: 2, grown_defects: 1 },
              { pass_id: 1, observed_at: nowISO(-600), pass_status: 'ok', device_key: body.args.device_key, linux_path: '/dev/sdb', sas_status: 'ok', temperature_c: 35, media_errors: null, grown_defects: 0 },
            ],
          }) });
        } else if (body.action_id === 'list_alerts') {
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
            success: true, available: true, schema_version: 3, has_more: false,
            items: [{ id: 'al-p1', domain: 'pcie', code: 'pcie_aer_rising', severity: 'warning', message: 'Persisted AER warning', first_seen: ts, last_seen: ts, active: true, occurrences: 4, evidence: ['aer_correctable +2'], rule_version: 'hba-monitor.alerts/v1' }],
          }) });
        } else if (body.action_id === 'list_events') {
          const offset = (body.args && body.args.offset) || 0;
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
            success: true, available: true, schema_version: 3, has_more: offset === 0,
            items: [{ id: `ev-p${offset}`, observed_at: ts, severity: 'warning', type: 'phy_transition', source: 'journalctl:kernel', controller_key: 'controller:sas:56c92bf000048d31', message: `Persisted event page ${offset}`, evidence: ['phy-0:0'] }],
          }) });
        } else if (body.action_id === 'list_findings') {
          route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
            success: true, available: true, schema_version: 3, has_more: false,
            items: [{ id: 'fd-p1', domain: 'sas_phy', code: 'phy_error_burst', severity: 'warning', confidence: 'low', message: 'Persisted finding', evidence: ['ev-p0'], alternatives: ['Cable'], recommended_checks: ['Check cable'], window_start: ts, window_end: ts, rule_version: 'v1', observed_at: ts }],
          }) });
        } else {
          route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ success: false, error: 'unexpected action' }) });
        }
      });
    }, async (page, actionsCalled) => {
      // Overview alerts & unassociated recent events
      assert(await page.locator('#alerts-list').textContent().then((t) => t.includes('Correctable AER errors')), 'Active alert missing');
      assert(await page.locator('#recent-events').textContent().then((t) => t.includes('unassociated')), 'Unassociated event badge missing');

      // Show unpopulated PHYs toggle honors ui_show_empty_phys=false initially
      assert(await page.locator('#topology').textContent().then((t) => t.includes('5 unpopulated unattached PHYs are collapsed')), 'Hidden empty PHY notice missing');
      await page.click('#toggle-empty-phys');
      assert(await page.locator('#topology').textContent().then((t) => !t.includes('collapsed by ui_show_empty_phys')), 'Toggled unpopulated PHYs did not reveal');

      // Drives section keeps SAS/SCSI and smart-disk ATA SMART strictly separate
      const drivesText = await page.locator('#drives').textContent();
      assert(drivesText.includes('was /dev/sdb'), 'Path rename badge missing');
      assert(drivesText.includes('Interface CRC (link)'), 'ATA SMART CRC error missing');
      assert(drivesText.includes('14 count'), 'ATA SMART CRC value missing');
      assert(drivesText.includes('Media errors (drive)'), 'SAS media error label missing');

      // Open PCIe persisted history drawer & drive history drawer
      await page.locator('.controller-card .history-drawer > summary').first().click();
      await page.waitForTimeout(150);
      assert(await page.locator('.controller-card .history-drawer').first().textContent().then((t) => t.includes('x4')), 'PCIe history row missing');

      await page.locator('.drive-card .history-drawer > summary').first().click();
      await page.waitForTimeout(150);
      const drvHistText = await page.locator('.drive-card .history-drawer').first().textContent();
      assert(drvHistText.includes('(from /dev/sdb)') && drvHistText.includes('unavailable'), 'Drive history move/null check failed');

      // Persisted events + Load more pagination + Findings tab
      await page.click('[data-history-source="persisted"]');
      await page.waitForTimeout(150);
      assert(await page.locator('#history-results').textContent().then((t) => t.includes('Persisted event page 0')), 'Persisted events missing');
      await page.click('#history-load-more');
      await page.waitForTimeout(150);
      assert(await page.locator('#history-results').textContent().then((t) => t.includes('Persisted event page 1')), 'Pagination Load more failed');

      await page.click('[data-history-tab="findings"]');
      await page.waitForTimeout(150);
      assert(await page.locator('#history-results').textContent().then((t) => t.includes('Persisted finding') && t.includes('confidence: low')), 'Findings tab failed');
      assert(await page.locator('#filter-phy').isHidden(), 'PHY filter must be hidden on Findings tab');
      assert(await page.locator('#filter-domain').isVisible(), 'Domain filter must be visible on Findings tab');

      // Ensure zero mutating actions exist in UI text or dispatched actions
      const bodyText = (await page.locator('body').textContent()).toLowerCase();
      assert(!/\b(flash firmware|rebuild raid|format disk|run self-test)\b/.test(bodyText), 'Mutation control text found');
      const allowedActions = new Set(['list_pcie_history', 'list_drive_history', 'list_alerts', 'list_events', 'list_findings']);
      for (const act of actionsCalled) {
        assert(allowedActions.has(act), `Disallowed action called: ${act}`);
      }

      // Keyboard Tab sanity check
      await page.keyboard.press('Tab');
      const focusedTag = await page.evaluate(() => document.activeElement && document.activeElement.tagName);
      assert(focusedTag === 'A' || focusedTag === 'BUTTON', `Unexpected initial tab target: ${focusedTag}`);

      if (SCREENSHOT_DIR) {
        fs.mkdirSync(SCREENSHOT_DIR, { recursive: true });
        await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'hba-desktop.png'), fullPage: true });
      }
    });

    // 2. Mobile viewport (375x812) with compact topology fallback
    await runScenario(browser, url, 'mobile-375', { width: 375, height: 812 }, async (page) => {
      await page.route('**/api/v2/plugins/hba-monitor/collect', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(makeRichPayload()) }));
      await page.route('**/api/v2/plugins/smart-disk/collect', (route) =>
        route.fulfill({ status: 404, body: 'not found' }));
      await page.route('**/api/v2/plugins/hba-monitor/action', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true, available: true, items: [], has_more: false }) }));
    }, async (page) => {
      assert(await page.locator('#topology-mode-note').textContent().then((t) => t.includes('narrow screen')), 'Mobile compact fallback not active');
      const drivesText = await page.locator('#drives').textContent();
      assert(drivesText.includes('smart-disk not installed'), 'Missing smart-disk caveat absent');
      assert(!drivesText.includes('healthy'), 'SATA must not appear healthy when smart-disk is absent');
      if (SCREENSHOT_DIR) {
        await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'hba-mobile-375.png'), fullPage: true });
      }
    });

    // 3. Mobile 390x844
    await runScenario(browser, url, 'mobile-390', { width: 390, height: 844 }, async (page) => {
      await page.route('**/api/v2/plugins/hba-monitor/collect', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(makeRichPayload()) }));
      await page.route('**/api/v2/plugins/smart-disk/collect', (route) =>
        route.fulfill({ status: 404, body: 'not found' }));
    }, async () => {});

    // 4. Empty (no HBA, no drives)
    await runScenario(browser, url, 'empty-host', { width: 1280, height: 800 }, async (page) => {
      const empty = makeRichPayload();
      empty.telemetry.discovery.adapters = [];
      empty.telemetry.observations.controllers = [];
      empty.telemetry.observations.pcie_links = [];
      empty.telemetry.observations.sas_ports = [];
      empty.telemetry.observations.sas_phys = [];
      empty.telemetry.observations.storage_devices = [];
      empty.telemetry.observations.events = [];
      empty.telemetry.observations.findings = [];
      empty.telemetry.observations.alerts = [];
      await page.route('**/api/v2/plugins/hba-monitor/collect', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(empty) }));
      await page.route('**/api/v2/plugins/smart-disk/collect', (route) =>
        route.fulfill({ status: 404, body: '' }));
    }, async (page) => {
      assert(await page.locator('#controllers').textContent().then((t) => t.includes('No monitored controller')), 'Empty controller message missing');
      assert(await page.locator('#drives').textContent().then((t) => t.includes('No HBA-attached drives')), 'Empty drives message missing');
    });

    // 5. Partial permissions + stale data
    await runScenario(browser, url, 'partial-perm-stale', { width: 1280, height: 800 }, async (page) => {
      const degraded = makeRichPayload({ ageOffsetSec: -600 });
      degraded.telemetry.event_source.state = 'permission_denied';
      degraded.telemetry.observations.events = [];
      degraded.telemetry.discovery.sources[2].state = 'permission_denied';
      degraded.telemetry.discovery.topology.complete = false;
      await page.route('**/api/v2/plugins/hba-monitor/collect', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(degraded) }));
      await page.route('**/api/v2/plugins/smart-disk/collect', (route) =>
        route.fulfill({ status: 404, body: '' }));
    }, async (page) => {
      assert(await page.locator('#freshness').textContent().then((t) => t.toLowerCase().includes('stale')), 'Stale indicator missing');
      assert(await page.locator('#recent-events').textContent().then((t) => t.includes('not evidence that controllers were quiet')), 'Permission-denied event caveat missing');
      assert(await page.locator('#topology-notice').textContent().then((t) => t.includes('sas_phy=permission_denied')), 'Incomplete topology notice missing');
    });

    // 6. Collect HTTP 500 error handling
    await runScenario(browser, url, 'error-http-500', { width: 1280, height: 800 }, async (page) => {
      await page.route('**/api/v2/plugins/hba-monitor/collect', (route) =>
        route.fulfill({ status: 500, body: 'boom' }));
      await page.route('**/api/v2/plugins/smart-disk/collect', (route) =>
        route.fulfill({ status: 404, body: '' }));
    }, async (page) => {
      assert(await page.locator('#banner').isVisible(), 'Error banner should be visible on HTTP 500');
      assert(await page.locator('#banner').textContent().then((t) => t.includes('HTTP 500')), 'HTTP 500 text missing in banner');
    });

    console.log('ALL HBA UI PLAYWRIGHT SCENARIOS PASSED');
  } finally {
    await browser.close();
    server.close();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
