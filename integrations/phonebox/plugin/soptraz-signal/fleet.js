(() => {
  'use strict';

  const PUSH_KEY = 'soptraz.signal.fleet';
  const MAX_NODES = 12;
  const MAX_METRICS = 8;
  const MAX_FINDINGS = 3;
  const METRIC_PRIORITY = [
    'diagnostic.status',
    'diagnostic.findings.critical',
    'diagnostic.findings.warning',
    'cpu.utilization',
    'memory.used',
    'memory.total',
    'system.memory.used_percent',
    'system.memory.used_bytes'
  ];

  const byId = (id) => document.getElementById(id);
  const title = byId('signal-title');
  const age = byId('signal-age');
  const empty = byId('signal-empty');
  const nodes = byId('signal-nodes');
  const footer = byId('signal-footer');
  let latestSummary = null;

  const text = (value, fallback = '') => {
    if (typeof value === 'string') return value.slice(0, 240);
    if (typeof value === 'number' && Number.isFinite(value)) return String(value);
    if (typeof value === 'boolean') return value ? 'Yes' : 'No';
    return fallback;
  };

  const translated = (key, fallback) => {
    try {
      const value = phonebox.t(key);
      return value && value !== key ? value : fallback;
    } catch {
      return fallback;
    }
  };

  const element = (tag, className, value) => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (value !== undefined) node.textContent = value;
    return node;
  };

  const clear = (container) => {
    while (container.firstChild) container.removeChild(container.firstChild);
  };

  const formatMetric = (metric) => {
    if (!metric || metric.availability === 'unknown' || metric.availability === 'unavailable' ||
        metric.availability === 'unsupported' || metric.availability === 'blocked' ||
        metric.availability === 'error' || metric.value === null || metric.value === undefined) {
      return translated('ui.unavailable', 'Unavailable');
    }
    let value;
    if (typeof metric.value === 'number' && Number.isFinite(metric.value)) {
      value = Number.isInteger(metric.value) ? String(metric.value) : String(Math.round(metric.value * 100) / 100);
    } else if (typeof metric.value === 'string' || typeof metric.value === 'boolean') {
      value = text(metric.value);
    } else {
      return translated('ui.invalid_value', 'Invalid value');
    }
    const unit = text(metric.unit);
    return unit ? value + ' ' + unit : value;
  };

  const metricLabel = (name) => ({
    'cpu.utilization': 'CPU',
    'cpu.temperature': 'CPU temperature',
    'memory.used': 'RAM used (PhoneBox)',
    'memory.total': 'RAM total (PhoneBox)',
    'system.memory.used_bytes': 'RAM used (SOPTRAZ)',
    'system.memory.used_percent': 'RAM used % (SOPTRAZ)',
    'system.memory.available_bytes': 'RAM available (SOPTRAZ)',
    'system.memory.total_bytes': 'RAM total (SOPTRAZ)',
    'system.processes.total': 'Processes',
    'system.processes.inspected': 'Processes inspected',
    'system.services.inspected': 'Services inspected',
    'system.services.returned': 'Services returned',
    'system.device_errors.returned': 'Device errors',
    'system.event_logs.inspected': 'Events inspected',
    'system.event_logs.returned': 'Events returned',
    'diagnostic.findings.info': 'Informational findings',
    'diagnostic.findings.unknown': 'Unclassified findings',
    'network.download': 'Network down',
    'network.upload': 'Network up',
    'system.uptime': 'Uptime',
    'diagnostic.status': 'SOPTRAZ status',
    'diagnostic.findings.critical': 'Critical findings',
    'diagnostic.findings.warning': 'Warnings'
  })[name] || text(name, 'Metric');

  const selectDisplayMetrics = (metrics) => {
    const priority = new Map(METRIC_PRIORITY.map((name, index) => [name, index]));
    return metrics.slice().sort((a, b) => {
      const left = priority.has(a && a.name) ? priority.get(a.name) : METRIC_PRIORITY.length;
      const right = priority.has(b && b.name) ? priority.get(b.name) : METRIC_PRIORITY.length;
      if (left !== right) return left - right;
      return text(a && a.name).localeCompare(text(b && b.name));
    });
  };

  const renderMetric = (metric) => {
    const item = element('div', 'signal__metric');
    item.appendChild(element('dt', '', metricLabel(text(metric.name))));
    item.appendChild(element('dd', '', formatMetric(metric)));
    return item;
  };

  const renderFinding = (finding) => {
    const item = element('p', 'signal__finding');
    item.appendChild(element('strong', '', text(finding.title, 'Diagnostic context')));
    item.appendChild(document.createTextNode(text(finding.summary, 'No summary available.')));
    return item;
  };

  const renderNode = (nodeData, options) => {
    const card = element('article', 'signal__node');
    const header = element('div', 'signal__node-header');
    const identity = text(nodeData.alias) || text(nodeData.deviceId, 'Unknown device');
    header.appendChild(element('div', 'signal__device', identity));

    const statusText = text(nodeData.status, 'unknown');
    const knownStatus = ['online', 'stale', 'offline'].includes(statusText) ? statusText : 'unknown';
    header.appendChild(element('span', 'signal__status signal__status--' + knownStatus, statusText));
    card.appendChild(header);

    if (options.showMetrics && Array.isArray(nodeData.metrics) && nodeData.metrics.length > 0) {
      const metrics = element('dl', 'signal__metrics');
      selectDisplayMetrics(nodeData.metrics).slice(0, MAX_METRICS).forEach((metric) => {
        if (metric && typeof metric === 'object') metrics.appendChild(renderMetric(metric));
      });
      card.appendChild(metrics);
      if (nodeData.metrics.length > MAX_METRICS) {
        card.appendChild(element('p', 'signal__footer',
          '+' + (nodeData.metrics.length - MAX_METRICS) + ' ' + translated('ui.more_metrics', 'more metrics')));
      }
    }

    if (options.showFindings && Array.isArray(nodeData.findings) && nodeData.findings.length > 0) {
      const section = element('section', 'signal__findings');
      section.appendChild(element('h3', '', translated('ui.diagnostic_context', 'Diagnostic context')));
      nodeData.findings.slice(0, MAX_FINDINGS).forEach((finding) => {
        if (finding && typeof finding === 'object') section.appendChild(renderFinding(finding));
      });
      card.appendChild(section);
    }

    return card;
  };

  const render = (summary) => {
    latestSummary = summary || null;
    title.textContent = text(phonebox.options.title, 'SOPTRAZ Signal');
    clear(nodes);
    footer.textContent = '';

    if (!summary || summary.schemaVersion !== 'signal.fleet.v1' || !Array.isArray(summary.nodes)) {
      empty.hidden = false;
      empty.textContent = translated('ui.no_data', 'No fleet summary has been pushed to this PhoneBox agent.');
      age.textContent = translated('ui.waiting', 'Waiting for data');
      return;
    }

    empty.hidden = summary.nodes.length > 0;
    if (summary.nodes.length === 0) {
      empty.textContent = translated('ui.empty_fleet', 'The fleet summary contains no nodes.');
    }
    const generated = Date.parse(summary.generatedAt);
    age.textContent = Number.isFinite(generated)
      ? translated('ui.updated', 'Updated') + ' ' + new Date(generated).toLocaleTimeString()
      : translated('ui.received', 'Received');

    const options = {
      showMetrics: phonebox.options.showMetrics !== false,
      showFindings: phonebox.options.showFindings !== false
    };
    summary.nodes.slice(0, MAX_NODES).forEach((nodeData) => {
      if (nodeData && typeof nodeData === 'object') nodes.appendChild(renderNode(nodeData, options));
    });
    if (summary.nodes.length > MAX_NODES) {
      footer.textContent = '+' + (summary.nodes.length - MAX_NODES) + ' ' + translated('ui.more_nodes', 'more nodes');
    }
  };

  phonebox.on('push', (items) => {
    const pushed = items && items[PUSH_KEY];
    render(pushed && pushed.data);
  });
  phonebox.on('options', () => render(latestSummary));
})();
