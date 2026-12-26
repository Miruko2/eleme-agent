import {
  ApplyUpdate,
  CheckForUpdate,
  ChooseAddress,
  CloseWindow,
  GetAlertDistance,
  GetMCPCommand,
  GetMonitoringState,
  GetOrderNote,
  GetSavedAddress,
  GetTracker,
  GetUpdateStatus,
  GetWindowMode,
  IslandGrabbed,
  ListAddresses,
  MinimizeWindow,
  OpenEleme,
  OpenOrders,
  OpenReleasesPage,
  SetAlertDistance,
  SetIslandVertical,
  SetOrderNote,
  SetWindowMode,
  ShowBrowser,
  StartMonitoring,
  StopMonitoring,
} from '../wailsjs/go/main/App';
import {EventsOn} from '../wailsjs/runtime/runtime';
import {animate, celebrate, ping, rollText, setHTML, setText, wait} from './motion.js';
import APP_ICON from './assets/images/appicon.svg?raw';
import {journeyStage, SCOOTER} from './scene.js';
import './app.css';

const native = Boolean(window.go?.main?.App);
const ALERTS = [[0, '仅送达'], [1000, '1 公里内'], [500, '500 米内']];
const STAGES = ['已下单', '商家接单', '骑手接单', '已取餐', '配送中', '已送达'];
const SHORT_STAGES = ['下单', '商家', '骑手', '取餐', '配送', '送达'];
// One tap adds or removes these. The agent writes the note on the checkout page.
const NOTE_PHRASES = ['放门口', '放前台', '别按门铃', '少放辣', '不要香菜', '不要葱', '少冰'];
// Matches the collapse transition in app.css: the window shrinks after it.
const ISLAND_COLLAPSE_MS = 360;

const urlParams = new URLSearchParams(window.location.search);
const previewMode = urlParams.get('mode');
const initialWindowMode = !native && previewMode?.startsWith('island')
  ? previewMode
  : 'dashboard';

const ICONS = {
  clock: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="8.5"/><path d="M12 7.5v5l3 1.8"/></svg>',
  rider: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 17.5a7 7 0 0 1 14 0"/><circle cx="12" cy="8" r="3.4"/><path d="M3.5 19.5h17"/></svg>',
  pin: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 21s6.5-5.5 6.5-11a6.5 6.5 0 1 0-13 0C5.5 15.5 12 21 12 21z"/><circle cx="12" cy="10" r="2.2"/></svg>',
  bowl: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 12h17a8.5 8.5 0 0 1-17 0z"/><path d="M8 8.5c0-1.6 1.4-2 1.4-3.5"/><path d="M12 8.5c0-1.6 1.4-2 1.4-3.5"/><path d="M16 8.5c0-1.6 1.4-2 1.4-3.5"/></svg>',
  external: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 4h6v6M20 4l-8.5 8.5"/><path d="M10 6H5a1 1 0 0 0-1 1v12a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-5"/></svg>',
  receipt: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 3.5h12v17l-3-2-3 2-3-2-3 2z"/><path d="M9 8h6M9 12h6M9 16h3"/></svg>',
  arrow: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12h14M14 7l5 5-5 5"/></svg>',
  play: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5.5v13l10-6.5z" fill="currentColor" stroke="none"/></svg>',
  pause: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14M16 5v14"/></svg>',
  copy: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="8" width="11" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h2"/></svg>',
  check: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.2 4.2L19 7"/></svg>',
  shield: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l7 3v5.5c0 4.4-2.9 7.7-7 9.5-4.1-1.8-7-5.1-7-9.5V6z"/><path d="M9 12l2.2 2.2L15.5 10"/></svg>',
  eye: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2.5 12s3.5-6 9.5-6 9.5 6 9.5 6-3.5 6-9.5 6-9.5-6-9.5-6z"/><circle cx="12" cy="12" r="2.6"/></svg>',
  hand: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 11V6.5a1.5 1.5 0 0 1 3 0V10M11 10V5a1.5 1.5 0 0 1 3 0v5M14 10V6.5a1.5 1.5 0 0 1 3 0V14c0 3.8-2.8 6.5-6.2 6.5-2.4 0-4-1.1-5.5-3.5L4 13.2a1.6 1.6 0 0 1 2.7-1.7L8 13"/></svg>',
  island: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="7.5" width="18" height="9" rx="4.5"/><circle cx="8" cy="12" r="1.7" fill="currentColor" stroke="none"/><path d="M12.5 12h4.5"/></svg>',
  chevronDown: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6.5 9.5L12 15l5.5-5.5"/></svg>',
  expand: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14.5 4.5H19.5V9.5M19.5 4.5L13.5 10.5M9.5 19.5H4.5V14.5M4.5 19.5L10.5 13.5"/></svg>',
  minimize: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 12h12"/></svg>',
  close: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 7l10 10M17 7L7 17"/></svg>',
  wallet: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5.5 6.5h11a2 2 0 0 1 2 2v8.5a2 2 0 0 1-2 2h-11a2 2 0 0 1-2-2V7.5"/><path d="M3.5 7.5a2 2 0 0 1 2-2.5H15"/><path d="M20.5 10.5h-5a2.25 2.25 0 0 0 0 4.5h5z"/></svg>',
  stand: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="3.5" width="8" height="17" rx="4"/><path d="M12 7.5v.01M12 12v4.5"/></svg>',
  lie: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="8" width="17" height="8" rx="4"/><path d="M7.5 12h.01M12 12h4.5"/></svg>',
  tuck: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 5h14M12 19V9.5M7.8 13.2L12 9l4.2 4.2"/></svg>',
  refresh: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M19 12a7 7 0 1 1-2.2-5.1"/><path d="M19.5 3.5v4.2h-4.2"/></svg>',
  bell: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M18 15.5H6l1.4-2.2V10a4.6 4.6 0 1 1 9.2 0v3.3z"/><path d="M10.2 18.2a2 2 0 0 0 3.6 0"/></svg>',
  download: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4.5v10.5M8 11.5l4 4 4-4"/><path d="M5 19h14"/></svg>',
};

const STAGE_ICONS = [
  '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 3.5h12v17l-3-2-3 2-3-2-3 2z"/><path d="M9 8h6M9 12h6M9 16h3"/></svg>',
  '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 10l1.7-5h12.6L20 10"/><path d="M4 10v1.5a2.5 2.5 0 0 0 2.5 2.5H6V20h12v-6h-.5a2.5 2.5 0 0 0 2.5-2.5V10z"/><path d="M10 20v-5h4v5"/></svg>',
  '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4.5 17.5a7.5 7.5 0 0 1 15 0"/><circle cx="12" cy="8" r="3.2"/><path d="M3 19.5h18"/></svg>',
  '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 8h14l1 12H4L5 8z"/><path d="M9 8V6a3 3 0 0 1 6 0v2"/><path d="M9 13l2 2 4-4"/></svg>',
  '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6.5h11v10.5H3zM14 10h4l3 3.5V17h-7z"/><circle cx="7" cy="18" r="2"/><circle cx="18" cy="18" r="2"/></svg>',
  '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 11L12 4l8.5 7v9.5h-17z"/><path d="M8 13l3 3 5.5-6"/></svg>',
];

function demoNow(offsetSeconds = 0) {
  return new Date(Date.now() - offsetSeconds * 1000).toISOString();
}

const demoOrder = (stage, status_key, status_label, raw_status, extra = {}) => ({
  stage,
  status_key,
  status_label,
  raw_status,
  stage_label: STAGES[stage],
  order_ref: '尾号 8972',
  highlights: [raw_status, extra.eta, extra.distance].filter(Boolean),
  ...extra,
});

const DEMO_RIDER = {rider: '陈师傅', eta: '预计 18:45 送达'};
const DEMO_ORDERS = [
  demoOrder(0, 'submitted', '已下单', '等待商家接单'),
  demoOrder(1, 'preparing', '商家已接单', '商家正在备餐', {eta: '预计 18:50 送达'}),
  demoOrder(2, 'rider_assigned', '骑手已接单', '骑手正在前往商家', {...DEMO_RIDER, distance: '距您 1.2km', distance_m: 1200}),
  demoOrder(3, 'picked_up', '骑手已取餐', '骑手已取到餐品', {...DEMO_RIDER, distance: '距您 1.4km', distance_m: 1400}),
  demoOrder(4, 'delivering', '配送中', '骑手正在送货', {...DEMO_RIDER, distance: '距您 1.1km', distance_m: 1100}),
  demoOrder(4, 'delivering', '配送中', '骑手正在送货', {...DEMO_RIDER, eta: '预计 18:42 送达', distance: '距您 380m', distance_m: 380}),
  demoOrder(5, 'delivered', '已送达', '订单已送达', {rider: '陈师傅'}),
];
// Browser preview only: ?step=0…6 shows one moment, ?demo=play runs them all,
// ?demo=unread shows an order whose status could not be read, and ?demo=pay the
// moment to pay.
const demoStep = Math.min(DEMO_ORDERS.length - 1, Math.max(0, Number(urlParams.get('step') ?? 2) || 0));

const demoAddress = {
  address_id: 'addr_0123456789abcdef',
  title: '滨江花园',
  alias: '家',
  tag: '常用',
  saved_at: demoNow(),
};

const demoAddresses = [
  {...demoAddress, title: '滨江花园 3栋1201', recipient_masked: '林••', phone_masked: '138****8000'},
  {address_id: 'addr_1123456789abcdef', title: '示例科技园 B座5楼前台', tag: '公司', recipient_masked: '林••', phone_masked: '138****8000'},
  {address_id: 'addr_2123456789abcdef', title: '滨江花园 9栋602', recipient_masked: '周•', phone_masked: '139****9000'},
  {address_id: 'addr_3123456789abcdef', title: '城南大学 学生公寓7号楼楼下外卖柜', tag: '学校', recipient_masked: '林••', phone_masked: '138****8000'},
  {address_id: 'addr_4123456789abcdef', title: '云上酒店(示例路店) 705', recipient_masked: '林••', phone_masked: '138****8000'},
];

const demoApi = {
  async ListAddresses() {
    await wait(900);
    return {addresses: demoAddresses};
  },
  async ChooseAddress(id) {
    await wait(700);
    const chosen = demoAddresses.find((address) => address.address_id === id);
    return {saved: {...chosen, title: chosen.title.split(' ')[0]}, applied: true, notice: '已在官方页面选好，之后点单都送到这里'};
  },
  async GetMCPCommand() {
    return '"C:\\path\\to\\eleme-agent.exe" --mcp';
  },
  async GetTracker() {
    return state.tracker;
  },
  async GetSavedAddress() {
    return state.savedAddress;
  },
  async OpenEleme() {
    return {url: 'https://h5.ele.me/minisite/pages/index/index', title: '首页', page_kind: 'home', page_label: '首页', logged_in: true, updated_at: demoNow(), fingerprint: 'demo-home', notice: '演示模式：这是本地界面预览，没有连接真实浏览器。'};
  },
  async OpenOrders() {
    return state.demoTracker;
  },
  async StartMonitoring(interval) {
    return `实时追踪已开启 · 每 ${interval} 秒读取一次`;
  },
  async StopMonitoring() {
    return '已暂停实时追踪';
  },
  async GetAlertDistance() {
    return state.alertDistance;
  },
  async GetMonitoringState() {
    return {active: state.monitoring, interval: state.interval, note: state.monitorNote};
  },
  async GetWindowMode() {
    return state.windowMode;
  },
  async SetWindowMode(mode) {
    if (mode === 'island' && state.dock) return `island-side-${state.dock}`;
    return mode === 'island-tucked' ? `island-tucked-${state.dock || 'top'}` : mode;
  },
  async SetIslandVertical(vertical) {
    state.dock = vertical ? 'right' : '';
    return vertical ? 'island-side-right' : 'island';
  },
  async IslandGrabbed() {},
  async ShowBrowser() {},
  async MinimizeWindow() {},
  async CloseWindow() {},
  async SetAlertDistance() {},
  async GetOrderNote() {
    return state.note;
  },
  async SetOrderNote(note) {
    return note.trim();
  },
  async GetUpdateStatus() {
    return state.update;
  },
  async CheckForUpdate() {
    applyUpdateStatus({state: 'checking', current_version: 'v0.4.4', manual: true});
    await wait(500);
    return applyUpdateStatus({
      state: 'available',
      current_version: 'v0.4.4',
      latest_version: 'v0.4.5',
      release_url: 'https://github.com/Miruko2/eleme-agent/releases',
      notes: '演示模式：发现新版本，点击可预览下载与校验过程。',
      available: true,
      can_auto_apply: true,
      manual: true,
    });
  },
  async ApplyUpdate() {
    for (const p of [18, 46, 78, 96]) {
      applyUpdateStatus({...state.update, state: 'downloading', progress: p});
      await wait(240);
    }
    applyUpdateStatus({...state.update, state: 'verifying', progress: 100});
    await wait(400);
    return applyUpdateStatus({...state.update, state: 'restarting', progress: 100});
  },
  async OpenReleasesPage() {},
};

const api = native
  ? {ApplyUpdate, CheckForUpdate, ChooseAddress, CloseWindow, GetAlertDistance, GetMCPCommand, GetMonitoringState, GetOrderNote, GetSavedAddress, GetTracker, GetUpdateStatus, GetWindowMode, IslandGrabbed, ListAddresses, MinimizeWindow, OpenEleme, OpenOrders, OpenReleasesPage, SetAlertDistance, SetIslandVertical, SetOrderNote, SetWindowMode, ShowBrowser, StartMonitoring, StopMonitoring}
  : demoApi;

const state = {
  tracker: null,
  demoTracker: null,
  windowMode: native ? '' : initialWindowMode, // '' until the backend says which form the window has
  dock: '', // edge of the screen that the island stands at, '' while it lies across
  monitoring: native ? false : true,
  everMonitored: native ? false : true,
  interval: 5,
  alertDistance: native ? 0 : 500,
  history: [],
  seen: new Set(),
  mcpCommand: '',
  copied: false,
  busy: '',
  savedAddress: native ? null : demoAddress, // the one used last
  note: native ? '' : '不要香菜，放门口', // as saved; the agent writes it on each order
  noteError: '',
  addresses: null, // the official list, once it has been read
  addressOpen: false,
  addressBusy: '', // 'list', or the id of the address being chosen
  addressNote: '',
  monitorNote: native ? '尚未开启' : '实时追踪已开启 · 每 5 秒读取一次',
  update: {state: 'idle', current_version: 'v0.4.4'},
};

state.demoTracker = {
  url: 'https://h5.ele.me/minisite/pages/order-detail/index',
  title: '订单详情',
  page_kind: 'order_detail',
  page_label: '订单详情',
  logged_in: true,
  order: DEMO_ORDERS[demoStep],
  updated_at: demoNow(),
  fingerprint: 'demo-rider-assigned',
};
const demoUnread = urlParams.get('demo') === 'unread';
if (demoUnread) Object.assign(state.demoTracker, {order: null, notice: '官方页面显示的状态是“示例状态”，程序还不认识这个状态。请以官方页面为准。'});
const demoPay = urlParams.get('demo') === 'pay';
if (demoPay) Object.assign(state.demoTracker, {order: null, pay_ready: true, page_kind: 'checkout', page_label: '结算页'});
if (!native && urlParams.get('demo') === 'update') {
  state.update = {
    state: 'available',
    current_version: 'v0.4.4',
    latest_version: 'v0.4.5',
    release_url: 'https://github.com/Miruko2/eleme-agent/releases',
    notes: '优化骑手状态解析与灵动岛动画体验',
    available: true,
    can_auto_apply: true,
  };
}
if (!native) state.tracker = state.demoTracker;

const app = document.querySelector('#app');
document.body.classList.toggle('is-native', native);
document.body.classList.toggle('is-transparent-preview', !native && urlParams.get('transparent') === '1');
app.innerHTML = `
  <div class="dashboard-frame" id="dashboardFrame">
    <main class="shell">
      <header class="topbar">
        <div class="brand">
          <div class="brand-mark" aria-hidden="true">${APP_ICON}</div>
          <h1>饿了么 Agent</h1>
          <div class="version-wrap">
            <button class="version-tag" id="versionTag" type="button" title="点击检查新版本">v0.4.4</button>
            <button class="update-pill" id="updateBtn" type="button" hidden></button>
            <button class="update-fallback" id="updateReleaseBtn" type="button" hidden>打开发布页</button>
          </div>
        </div>
        <div class="header-side">
          <span class="header-fact"><i class="status-dot"></i><span>MCP 已就绪</span></span>
          <button class="island-switch" id="toIslandBtn" type="button" title="切换为常驻置顶的桌面悬浮灵动岛">${ICONS.island}<span>灵动岛</span></button>
          <div class="win-controls" aria-label="窗口控制">
            <button class="win-btn" id="winMinBtn" type="button" aria-label="最小化" title="最小化">${ICONS.minimize}</button>
            <button class="win-btn win-btn-close" id="winCloseBtn" type="button" aria-label="关闭" title="关闭">${ICONS.close}</button>
          </div>
        </div>
      </header>

      <div class="dashboard">
        <section class="tracking-card" id="trackingCard" aria-label="送餐进度">
          <div class="hero">
            <div class="status-top">
              <span class="status-badge" id="statusBadge">进行中</span>
              <span class="order-ref" id="orderRef"></span>
              <span class="read-stamp"><svg class="read-ring" id="refreshOrb" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="6"/><circle class="read-arc" cx="8" cy="8" r="6" pathLength="1"/></svg><span id="updatedText">尚未读取页面</span></span>
            </div>
            <h2 id="statusTitle">等待你的下一餐</h2>
            <p class="status-subtitle" id="statusSubtitle">打开饿了么，Agent 可以帮你找店、选餐、加购；下单后这里会持续刷新送餐进度。</p>

            <div class="metrics" id="metrics">
              ${[0, 1, 2].map(() => '<div class="metric"><div class="metric-head"><span class="metric-icon"></span><span class="metric-label"></span></div><div class="metric-value"></div><div class="metric-caption"></div></div>').join('')}
            </div>

            <div class="journey" id="journey">
              <div class="route-rider" aria-hidden="true">${SCOOTER}</div>
              <div class="stepper" id="stepper">
                <div class="step-track"><i></i></div>
                ${STAGES.map((label, index) => `<div class="step"><div class="step-node"><span class="step-icon">${STAGE_ICONS[index]}</span><span class="step-check">${ICONS.check}</span></div><div class="step-label">${label}</div></div>`).join('')}
              </div>
              <div class="route-party" id="sceneParty" aria-hidden="true"></div>
            </div>
          </div>

          <div class="updates-panel">
            <div class="updates-head"><h3>页面动态</h3><span>来自饿了么官方页面</span></div>
            <div class="updates-list" id="updatesList">
              <ul class="timeline-list" id="timeline"></ul>
              <p class="updates-empty" id="updatesEmpty"></p>
            </div>
          </div>
        </section>

        <aside class="side-column">
          <section class="control-card">
            <div class="control-head">
              <h3>浏览器与追踪</h3>
              <div class="monitor-state" id="monitorState"><i></i><span id="monitorStateText">未开启</span></div>
            </div>

            <span class="field-label">收货地址</span>
            <button class="address-top" id="savedAddressBox" type="button" aria-expanded="false" aria-controls="addressPanel">
              <span class="info-icon">${ICONS.pin}</span>
              <span class="info-copy">
                <strong id="savedAddressLabel"></strong>
                <span id="savedAddressHint"></span>
              </span>
              <span class="address-chevron">${ICONS.chevronDown}</span>
            </button>
            <div class="info-row">
              <span class="info-icon"><i class="page-dot" id="pageDot"></i></span>
              <div class="info-copy">
                <strong id="pageLabel">尚未连接独立浏览器</strong>
                <span id="pageUrl">点击“打开饿了么”开始</span>
              </div>
            </div>

            <div class="open-actions">
              <button class="btn btn-primary" id="openHomeBtn" type="button">${ICONS.external}<span>打开饿了么</span></button>
              <button class="btn btn-outline" id="openOrdersBtn" type="button">${ICONS.receipt}<span>打开订单</span></button>
            </div>

            <div class="tracking-controls">
              <div class="option-row">
                <span class="option-label">刷新频率</span>
                <div class="segment" id="intervalOptions" role="group" aria-label="刷新频率">
                  ${[3, 5, 10].map((sec) => `<button type="button" class="segment-chip${sec === 5 ? ' active' : ''}" data-interval="${sec}">${sec} 秒</button>`).join('')}
                </div>
              </div>
              <div class="option-row" title="开启实时追踪后生效。送达、取消或退款总会通知；也可以在骑手靠近时多通知一次">
                <span class="option-label">系统通知</span>
                <div class="segment" id="alertOptions" role="group" aria-label="系统通知">
                  ${ALERTS.map(([metres, label]) => `<button type="button" class="segment-chip" data-alert="${metres}">${label}</button>`).join('')}
                </div>
              </div>
              <button class="btn btn-track" id="monitorBtn" type="button">${ICONS.play}<span>开启实时追踪</span></button>
              <div class="monitor-note" id="monitorNote">${state.monitorNote}</div>
            </div>
          </section>

          <section class="agent-card">
            <div class="agent-head">
              <h3 id="noteTitle">让 Agent 帮你备注</h3>
              <button class="note-clear" id="noteClearBtn" type="button" hidden>清空</button>
            </div>
            <div class="note-chips" id="noteChips" role="group" aria-label="常用备注">
              ${NOTE_PHRASES.map((phrase) => `<button type="button" class="note-chip" data-note="${phrase}">${phrase}</button>`).join('')}
            </div>
            <textarea class="note-input" id="noteInput" rows="2" maxlength="60" aria-labelledby="noteTitle" placeholder="其他要求，例如：米饭多一点"></textarea>
            <p class="note-status" id="noteStatus" role="status"></p>
            <div class="mcp-box">
              <div class="mcp-head"><span>MCP 启动命令</span><span>21 个工具</span></div>
              <div class="mcp-command-row">
                <code id="mcpCommand">eleme-agent.exe --mcp</code>
                <button class="copy-btn" id="copyBtn" type="button" aria-label="复制 MCP 启动命令"><span class="copy-icon">${ICONS.copy}${ICONS.check}</span><span id="copyLabel">复制</span></button>
              </div>
            </div>
          </section>
          <div class="address-panel" id="addressPanel" role="group" aria-label="选择收货地址" inert>
            <div class="address-head">
              <h3>送到哪里</h3>
              <button class="address-tool" id="addressRefreshBtn" type="button" aria-label="重新读取地址" title="重新读取官方地址">${ICONS.refresh}</button>
              <button class="address-tool" id="addressCloseBtn" type="button" aria-label="收起" title="收起">${ICONS.close}</button>
            </div>
            <div class="address-list" id="addressList"></div>
            <p class="address-note" id="addressNote" role="status"></p>
          </div>
        </aside>
      </div>

      <footer class="trust-bar">
        <span>${ICONS.shield}<strong>只在本机</strong>不读取 Cookie、Token 或支付信息</span>
        <span>${ICONS.eye}<strong>只看官方页面</strong>按渲染文字更新，不调用私有接口</span>
        <span>${ICONS.hand}<strong>关键一步留给你</strong>登录、提交订单、付款由你亲自完成</span>
      </footer>
    </main>
  </div>

  <div class="island-stage" id="islandStage">
    <div class="island-shell" id="islandShell">
      <div class="island-head" id="islandHead">
        <div class="island-pod" id="islandPod">
          <svg class="island-ring" viewBox="0 0 40 40" aria-hidden="true"><circle cx="20" cy="20" r="18"/><circle class="island-ring-value" cx="20" cy="20" r="18" pathLength="1"/></svg>
          <span class="island-pod-icon" id="islandPodIcon">${ICONS.bowl}</span>
        </div>
        <div class="island-copy" id="islandDragCopy" title="拖动可移动；拖到屏幕左右边变竖排，拖出上边收起；双击回到完整看板">
          <div class="island-copy-compact">
            <strong id="islandTitle">等待你的下一餐</strong>
            <span class="island-meta" id="islandMeta">单击展开</span>
          </div>
          <div class="island-copy-open">
            <div class="island-card-meta">
              <span class="island-card-badge" id="islandCardBadge">进行中</span>
              <span id="islandCardRef"></span>
              <span class="island-card-stamp" id="islandCardStamp"></span>
            </div>
            <strong id="islandCardTitle">等待你的下一餐</strong>
          </div>
        </div>
        <div class="island-head-right">
          <span class="island-metric" id="islandMetric">待命中</span>
          <button class="island-pay" type="button" data-pay title="把付款窗口带到最前面">去付款</button>
          <button class="island-icon-btn island-more" id="islandStandBtn" type="button">${ICONS.stand}</button>
          <button class="island-icon-btn island-more" id="islandTuckBtn" type="button" aria-label="先收起来" title="先收起来，点屏幕边上的小条叫回来">${ICONS.tuck}</button>
          <button class="island-icon-btn island-toggle" id="islandExpandBtn" type="button" aria-label="展开灵动岛" title="展开快捷卡片">${ICONS.chevronDown}</button>
          <button class="island-icon-btn island-full" id="islandFullBtn" type="button" aria-label="回到完整看板" title="回到完整看板">${ICONS.expand}</button>
          <button class="island-icon-btn island-icon-close" id="islandCloseBtn" type="button" aria-label="关闭" title="关闭">${ICONS.close}</button>
        </div>
      </div>

      <div class="island-body" id="islandBody">
        <div class="island-route" id="islandRoute">
          <div class="island-rider">${SCOOTER}</div>
          <div class="step-track"><i></i></div>
          ${SHORT_STAGES.map((label) => `<div class="istep"><span class="istep-dot"></span><span class="istep-label">${label}</span></div>`).join('')}
        </div>
        <div class="island-stats" id="islandStats">
          ${[0, 1, 2].map(() => '<div class="istat"><span class="istat-label"></span><strong class="istat-val"></strong></div>').join('')}
        </div>
        <div class="island-footer">
          <button class="island-chip-btn" id="islandTrackBtn" type="button"><i class="island-chip-dot"></i><span id="islandTrackLabel">开启追踪</span></button>
          <button class="island-chip-btn" id="islandAlertBtn" type="button">${ICONS.bell}<span id="islandAlertLabel">仅送达</span></button>
          <button class="island-chip-btn" id="islandOrdersBtn" type="button">${ICONS.receipt}<span id="islandOrdersLabel">订单</span></button>
          <button class="island-chip-btn island-chip-accent" id="islandExpandFullBtn" type="button">${ICONS.expand}<span>完整看板</span></button>
        </div>
      </div>
    </div>
    <button class="island-handle" id="islandHandle" type="button" aria-label="叫回灵动岛" title="点一下叫回灵动岛"><i></i></button>
  </div>
`;

const $ = (id) => document.getElementById(id);
const esc = (value) => String(value ?? '').replace(/[&<>"']/g, (char) => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'}[char]));
const clip = (value, max = 60) => Array.from(String(value || '')).length > max ? Array.from(String(value)).slice(0, max).join('') + '…' : String(value || '');

function formatClock(value) {
  const date = value ? new Date(value) : new Date();
  if (Number.isNaN(date.getTime())) return '--:--:--';
  return date.toLocaleTimeString('zh-CN', {hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit'});
}

function resetHistory() {
  state.history = [];
  state.seen = new Set();
}

function applyTracker(tracker) {
  if (!tracker) return;
  if (Object.prototype.hasOwnProperty.call(tracker, 'saved_address')) {
    state.savedAddress = tracker.saved_address || null;
  }
  const prev = state.tracker;
  const order = tracker.order;
  const justDelivered = order?.stage >= 5 && prev?.order?.stage >= 0 && prev.order.stage < 5;
  if (prev?.order && order) {
    const changedOrder = prev.order.order_ref && order.order_ref && prev.order.order_ref !== order.order_ref;
    const newCycle = prev.order.stage >= 5 && order.stage >= 0 && order.stage <= 2;
    if (changedOrder || newCycle) resetHistory();
  }
  if (order && tracker.page_kind !== 'error') {
    const lines = order.highlights?.length ? order.highlights : [order.raw_status || order.status_label];
    const stamp = formatClock(tracker.updated_at);
    [...lines].reverse().forEach((line) => {
      if (!line || state.seen.has(line)) return;
      state.seen.add(line);
      state.history.unshift({text: line, time: stamp, primary: line === (order.raw_status || order.status_label)});
    });
    state.history = state.history.slice(0, 8);
  }
  state.tracker = tracker;
  renderAll();
  showReading();
  if (justDelivered) setTimeout(() => celebrate($('sceneParty')), 1100);
}

let readRing = null;

// showReading marks the arrival of one reading: a ripple on the live dots, and
// a ring that fills until the next one is due.
function showReading() {
  const live = state.monitoring && !state.tracker?.stale && currentMode(state.tracker) !== 'error';
  readRing?.cancel();
  readRing = null;
  if (!live || !state.windowMode) return;
  if (state.windowMode === 'dashboard') {
    readRing = animate($('refreshOrb').querySelector('.read-arc'), [{strokeDashoffset: 1}, {strokeDashoffset: 0}], {duration: state.interval * 1000, easing: 'linear', fill: 'forwards'});
    ping($('monitorState').querySelector('i'));
  } else {
    ping($('islandPod'));
  }
}

function currentMode(tracker) {
  if (!tracker) return 'idle';
  if (tracker.error || tracker.page_kind === 'error') return 'error';
  if (tracker.page_kind === 'login') return 'login';
  if (tracker.pay_ready) return 'pay';
  if (tracker.order) return 'order';
  // There is an order, but its status could not be read.
  if (tracker.page_kind === 'order_detail' || (tracker.page_kind === 'orders' && tracker.logged_in)) return 'unread';
  return 'idle';
}

function isNearby(order) {
  const limit = state.alertDistance > 0 ? state.alertDistance : 500;
  return Boolean(order) && order.stage >= 3 && order.stage < 5 && order.distance_m > 0 && order.distance_m <= limit;
}

function metricETA(order, mode) {
  if (mode === 'unread') return {label: '预计送达', value: '读不到', caption: '请看官方订单页', tone: 'gray', icon: 'clock'};
  if (mode === 'pay') return {label: '预计送达', value: '待支付', caption: '支付完成后开始计算', tone: 'orange', icon: 'clock'};
  if (mode !== 'order' || !order) return {label: '预计送达', value: '待下单', caption: '下单后显示预计时间', tone: 'orange', icon: 'clock'};
  if (order.stage >= 5 || order.status_key === 'delivered') return {label: '配送结果', value: '已送达', caption: '这一单已顺利抵达', tone: 'green', icon: 'check'};
  if (order.stage < 0) return {label: '订单状态', value: order.status_label || '已结束', caption: '以官方页面为准', tone: 'gray', icon: 'receipt'};
  if (order.status_key === 'pending_payment') return {label: '预计送达', value: '待支付', caption: '支付完成后开始计算', tone: 'orange', icon: 'clock'};
  const raw = String(order.eta || '');
  const time = raw.match(/\b(?:[01]?\d|2[0-3]):[0-5]\d\b/);
  if (time) return {label: '预计送达', value: time[0], caption: raw, tone: 'orange', icon: 'clock'};
  const mins = raw.match(/(?:约|预计|还有|还需)\s*(\d+)\s*分钟/);
  if (mins) return {label: '预计还需', value: `${mins[1]} 分钟`, caption: raw, tone: 'orange', icon: 'clock'};
  if (raw) return {label: '配送提示', value: clip(raw, 14), caption: '页面显示的预计时间', tone: 'orange', icon: 'clock'};
  return {label: '预计送达', value: '更新中', caption: '等待商家或骑手更新', tone: 'orange', icon: 'clock'};
}

function metricRider(order, mode) {
  if (mode === 'unread') return {label: '配送骑手', value: '读不到', caption: '请看官方订单页', tone: 'ink', icon: 'rider', avatar: ''};
  if (mode !== 'order' || !order) return {label: '配送骑手', value: '待接单', caption: '接单后会显示在这里', tone: 'ink', icon: 'rider', avatar: ''};
  if (order.rider) return {label: '配送骑手', value: order.rider, caption: '来自官方订单页', tone: 'ink', icon: 'rider', avatar: Array.from(order.rider)[0] || '骑'};
  if (order.status_key === 'in_progress') return {label: '配送骑手', value: '同步中', caption: '进入订单详情后显示骑手', tone: 'ink', icon: 'rider', avatar: ''};
  if (order.stage >= 5) return {label: '配送骑手', value: '已完成配送', caption: '页面未展示骑手姓名', tone: 'ink', icon: 'rider', avatar: ''};
  if (order.stage >= 2) return {label: '配送骑手', value: '已接单', caption: '姓名以官方页面为准', tone: 'ink', icon: 'rider', avatar: ''};
  return {label: '配送骑手', value: '待分配', caption: '商家接单后骑手会接单', tone: 'ink', icon: 'rider', avatar: ''};
}

function metricThird(order, mode) {
  if (mode === 'order' && order?.distance) {
    const value = String(order.distance).replace(/^距(?:离)?[你您]?\s*/, '').replace(/\s+/g, ' ');
    return {label: '距你还有', value, caption: order.distance, tone: 'blue', icon: 'pin'};
  }
  if (mode === 'order' && order?.stage >= 5) return {label: '订单凭证', value: order.order_ref || '已送达', caption: order.order_ref ? '仅显示尾号，保护隐私' : '可在官方订单页查看详情', tone: 'blue', icon: 'receipt'};
  if (mode === 'order' && order?.order_ref) return {label: '订单', value: order.order_ref, caption: '仅显示尾号，保护隐私', tone: 'blue', icon: 'receipt'};
  return {label: '实时进度', value: `每 ${state.interval} 秒`, caption: '来自饿了么官方页面', tone: 'blue', icon: 'eye'};
}

function renderMetrics(order, mode) {
  const items = [metricETA(order, mode), metricRider(order, mode), metricThird(order, mode)];
  [...$('metrics').children].forEach((el, index) => {
    const item = items[index];
    el.dataset.tone = item.tone;
    setHTML(el.querySelector('.metric-icon'), ICONS[item.icon] || ICONS.clock);
    el.querySelector('.metric-label').textContent = item.label;
    const value = el.querySelector('.metric-value');
    rollText(value, item.value);
    value.classList.toggle('is-long', Array.from(item.value).length > 7);
    value.classList.toggle('is-text', /[^\x00-\x7f]/.test(item.value)); // Chinese reads larger than digits
    if (item.avatar) value.dataset.avatar = item.avatar;
    else delete value.dataset.avatar;
    const caption = el.querySelector('.metric-caption');
    caption.textContent = item.caption;
    caption.title = item.caption;
  });
}

function renderJourney(order, mode) {
  const active = mode === 'order' ? order.stage : -1;
  const journey = $('journey');
  journey.style.setProperty('--at', String(journeyStage(active >= 0 ? order : null)));
  journey.classList.toggle('is-idle', active < 0);
  journey.classList.toggle('has-rider', active >= 2);
  journey.classList.toggle('is-riding', state.monitoring && !state.tracker?.stale && (active === 2 || active === 4));
  journey.classList.toggle('is-near', mode === 'order' && isNearby(order));
  journey.classList.toggle('is-complete', active >= 5);
  document.querySelectorAll('#stepper .step').forEach((step, index) => markStep(step, index, active));
}

function markStep(step, index, active) {
  step.classList.toggle('done', active > index);
  step.classList.toggle('active', active === index);
}

function renderUpdates(tracker, mode) {
  const order = tracker?.order;
  // With an order on screen, show how old the official page's content is rather
  // than when we last looked at it.
  const contentTime = order && tracker.page_loaded_at ? tracker.page_loaded_at : tracker?.updated_at;
  let updated = '尚未读取页面';
  if (mode === 'error') updated = `连接中断 ${formatClock(tracker.updated_at)}`;
  else if (tracker?.stale) updated = `刷新失败，内容停在 ${formatClock(contentTime)}`;
  else if (contentTime) updated = `${order ? '官方页面更新于' : state.monitoring ? '自动刷新' : '最近读取'} ${formatClock(contentTime)}`;
  $('updatedText').textContent = updated;
  const live = state.monitoring && mode !== 'error' && !tracker?.stale;
  $('refreshOrb').classList.toggle('is-live', live);
  if (!live) {
    readRing?.cancel();
    readRing = null;
  }
  const items = order ? state.history : [];
  renderTimeline(items);
  $('updatesEmpty').hidden = items.length > 0;
  $('updatesEmpty').textContent = mode === 'login'
    ? '登录后打开“订单”，这里会记录页面返回的每一条送餐动态。'
    : mode === 'unread'
      ? '暂时读不到这笔订单的状态，读到后动态会继续出现在这里。'
      : mode === 'error'
        ? '还没有连上独立浏览器。点击右侧“打开饿了么”即可重新连接。'
        : '下单后，商家接单、骑手取餐、配送和送达的动态会出现在这里。';
}

// renderTimeline keeps existing rows, so only new entries slide in.
function renderTimeline(items) {
  const list = $('timeline');
  const known = new Map([...list.children].map((row) => [row.dataset.key, row]));
  const fresh = [];
  items.forEach((item, index) => {
    const key = `${item.time} ${item.text}`;
    let row = known.get(key);
    if (!row) {
      row = document.createElement('li');
      row.dataset.key = key;
      row.innerHTML = `<i class="timeline-dot"></i><span class="timeline-text">${esc(item.text)}</span><time>${esc(item.time)}</time>`;
      fresh.push(row);
    }
    known.delete(key);
    row.classList.toggle('is-primary', item.primary);
    if (list.children[index] !== row) list.insertBefore(row, list.children[index] || null);
  });
  known.forEach((row) => row.remove());
  if (!fresh.length || fresh.length === items.length) return;
  const shift = fresh.reduce((height, row) => height + row.offsetHeight, 0);
  animate(list, [{transform: `translateY(${-shift}px)`}, {transform: 'none'}], {duration: 520});
  fresh.forEach((row) => animate(row, [{opacity: 0}, {opacity: 1}], {duration: 640}));
}

function renderTracker() {
  const tracker = state.tracker;
  const mode = currentMode(tracker);
  const order = tracker?.order || null;
  let title = '等待你的下一餐';
  let subtitle = '打开饿了么，Agent 可以帮你找店、选餐、加购；下单后这里会持续刷新送餐进度。';
  let badge = '待命中';
  let badgeTone = 'neutral';

  if (mode === 'order') {
    title = order.raw_status || order.status_label || '配送进行中';
    badge = order.raw_status === order.status_label ? (order.stage >= 5 ? '已完成' : order.stage < 0 ? '已结束' : '进行中') : order.status_label;
    badgeTone = order.stage >= 5 ? 'green' : order.stage < 0 ? 'gray' : order.status_key === 'pending_payment' ? 'amber' : 'orange';
    if (order.stage >= 5) subtitle = '这一单已送达。好好吃饭，下一顿继续交给我。';
    else if (order.stage < 0) subtitle = '官方页面显示这笔订单已结束；如状态与预期不同，请在官方页面查看详情。';
    else if (order.status_key === 'pending_payment') subtitle = '订单正在等待支付。完成支付后，商家才会开始备餐。';
    else if (order.status_key === 'in_progress') subtitle = '订单列表显示该单正在进行中，正在同步详情以获取骑手与实时距离。';
    else if (order.stage === 0) subtitle = '订单已提交，正在等待商家确认。页面有变化会自动刷新。';
    else if (order.stage === 1) subtitle = '商家已经接单，正在为你准备餐品。';
    else if (order.status_key === 'picking_up') subtitle = '骑手正在商家取餐，取到后就会出发。';
    else if (order.stage === 2) subtitle = '骑手已接单，正在赶往商家取餐。';
    else if (order.stage === 3) subtitle = '骑手已取到餐品，马上就要出发配送。';
    else subtitle = '餐品正在路上。页面有新的配送进展时会自动刷新。';
    if (tracker.alert_problem) subtitle = tracker.alert_problem;
  } else if (mode === 'pay') {
    title = '请核对订单并付款';
    subtitle = '在独立浏览器里核对地址、餐品和金额，再由你亲自付款。付款后这里会自动缩成灵动岛。';
    badge = '等你付款';
    badgeTone = 'amber';
  } else if (mode === 'login') {
    title = '请先在浏览器中登录';
    subtitle = tracker.notice || '在弹出的独立浏览器窗口里手动完成登录，然后点击“打开订单”。';
    badge = '需要登录';
    badgeTone = 'amber';
  } else if (mode === 'error') {
    title = '暂时没有连上浏览器';
    subtitle = tracker.notice || '点击右侧“打开饿了么”重新启动独立浏览器窗口。';
    badge = '未连接';
    badgeTone = 'red';
  } else if (mode === 'unread') {
    title = '暂时读不到订单状态';
    subtitle = tracker.notice || '请以独立浏览器里的官方订单页为准，程序会继续尝试读取。';
    badge = '待确认';
    badgeTone = 'amber';
  } else if (tracker) {
    title = tracker.page_kind === 'home' ? '饿了么已打开' : tracker.page_kind === 'other' ? '正在浏览官方页面' : `${tracker.page_label || '页面'}已连接`;
    subtitle = tracker.notice || '当前不在订单页。点开订单后，这里会显示送餐进度。';
    badge = '已连接';
    badgeTone = 'blue';
  }

  setText($('statusTitle'), title);
  setText($('statusSubtitle'), subtitle);
  const badgeEl = $('statusBadge');
  setText(badgeEl, badge);
  badgeEl.dataset.tone = badgeTone;
  $('orderRef').textContent = mode === 'order' && order.order_ref ? order.order_ref : '';
  renderJourney(order, mode);
  renderMetrics(order, mode);
  renderUpdates(tracker, mode);
  renderControls(tracker, mode);
}

function renderControls(tracker, mode) {
  const interrupted = state.monitoring && mode === 'error';
  $('monitorState').className = 'monitor-state' + (state.monitoring && !interrupted ? ' active' : '');
  $('monitorStateText').textContent = interrupted ? '连接中断' : state.monitoring ? '正在追踪' : state.everMonitored ? '已暂停' : '未开启';
  const connected = tracker && !tracker.error && tracker.page_kind !== 'error';
  $('pageLabel').textContent = connected ? tracker.page_label || '官方页面' : '尚未连接独立浏览器';
  let pathText = '点击“打开饿了么”开始';
  if (connected) {
    try {
      const parsed = new URL(tracker.url);
      pathText = parsed.hostname + (parsed.pathname.length > 34 ? parsed.pathname.slice(0, 34) + '…' : parsed.pathname);
    } catch (error) {
      pathText = tracker.url || '官方页面';
    }
  }
  $('pageUrl').textContent = pathText;
  $('pageDot').className = 'page-dot' + (connected ? ' online' : tracker?.page_kind === 'error' ? ' error' : '');
  document.querySelectorAll('[data-interval]').forEach((chip) => markChip(chip, Number(chip.dataset.interval) === state.interval));
  document.querySelectorAll('[data-alert]').forEach((chip) => markChip(chip, Number(chip.dataset.alert) === state.alertDistance));
  document.querySelectorAll('.segment').forEach(placeThumb);
  // While a payment is waiting, nothing here should lead away from it by accident.
  const paying = mode === 'pay';
  setHTML($('openHomeBtn'), paying ? `${ICONS.wallet}<span>去付款</span>` : `${ICONS.external}<span>打开饿了么</span>`);
  setHTML($('openOrdersBtn'), `${ICONS.receipt}<span>${paying ? '已付款，看订单' : '打开订单'}</span>`);
  $('openHomeBtn').classList.toggle('is-calling', paying);
  const btn = $('monitorBtn');
  setHTML(btn, state.monitoring ? `${ICONS.pause}<span>暂停实时追踪</span>` : `${ICONS.play}<span>开启实时追踪</span>`);
  btn.classList.toggle('is-paused', state.monitoring);
  document.body.classList.toggle('is-live', state.monitoring && !interrupted);
  $('monitorNote').textContent = state.monitorNote;
  document.querySelectorAll('button').forEach((button) => { if (button.dataset.keepDisabled !== 'true' && button.dataset.busy !== 'true') button.disabled = Boolean(state.busy); });
}

function markChip(chip, active) {
  chip.classList.toggle('active', active);
  chip.setAttribute('aria-pressed', String(active));
}

// placeThumb moves the highlight of a segmented control under its active chip.
function placeThumb(segment) {
  const chip = segment.querySelector('.active');
  if (!chip || !chip.offsetWidth) return;
  segment.style.setProperty('--thumb-x', `${chip.offsetLeft}px`);
  segment.style.setProperty('--thumb-w', `${chip.offsetWidth}px`);
  if (!segment.classList.contains('ready')) requestAnimationFrame(() => segment.classList.add('ready'));
}

function renderAgent() {
  $('mcpCommand').textContent = 'eleme-agent.exe --mcp';
  $('mcpCommand').title = state.mcpCommand || 'eleme-agent.exe --mcp';
  $('copyLabel').textContent = state.copied ? '已复制' : '复制';
  $('copyBtn').classList.toggle('copied', state.copied);
}

// The note is one line of phrases. The chips add and remove them; anything else
// can be typed.
const noteParts = (note) => note.split(/[，,、；;。\n]+/).map((part) => part.trim()).filter(Boolean);

function renderNote() {
  const draft = $('noteInput').value;
  const parts = noteParts(draft);
  document.querySelectorAll('[data-note]').forEach((chip) => markChip(chip, parts.includes(chip.dataset.note)));
  $('noteClearBtn').hidden = !draft;
  const status = $('noteStatus');
  status.textContent = state.noteError
    || (state.note ? '已记下，Agent 下单时写进结算页。清空前每单都带' : '点选或输入，Agent 下单时写进结算页');
  status.classList.toggle('is-error', Boolean(state.noteError));
}

let noteSaving = Promise.resolve();

// saveNote queues the writes, so that the last change is the one that stays.
function saveNote(note) {
  noteSaving = noteSaving.then(async () => {
    try {
      state.note = await api.SetOrderNote(note);
      state.noteError = '';
      if ($('noteInput').value === note) $('noteInput').value = state.note;
    } catch (error) {
      state.noteError = '没有保存：' + (error?.message || String(error));
    }
    renderNote();
  });
}

function changeNote(note) {
  $('noteInput').value = note;
  state.noteError = '';
  renderNote();
  saveNote(note);
}

function renderSavedAddress() {
  const address = state.savedAddress;
  const label = !address ? '选择收货地址'
    : address.alias && address.alias !== address.title ? `${address.alias} · ${address.title}` : address.title;
  const box = $('savedAddressBox');
  setText($('savedAddressLabel'), clip(label, 24));
  box.title = address ? `${label}\n以后点单默认送到这里，点开可以换` : '点开后从饿了么官方地址里选';
  // The door number is only known while the official list is in memory.
  const door = state.addresses?.find((item) => item.address_id === address?.address_id)?.title.split(' ').slice(1).join(' ');
  $('savedAddressHint').textContent = !address ? '从饿了么已存的地址里选' : door ? `${door} · 点开可换` : '上次用的地址，点开可换';
  box.setAttribute('aria-expanded', String(state.addressOpen));
  renderAddressPanel();
}

function addressCardHTML(address) {
  const [place, ...door] = String(address.title || '').split(' ');
  const chosen = address.address_id === state.savedAddress?.address_id;
  const more = [door.join(' '), address.detail].filter(Boolean).join(' ');
  const who = [address.recipient_masked, address.phone_masked].filter(Boolean).join(' ');
  return `<button class="address-card${chosen ? ' is-chosen' : ''}" type="button" data-address="${esc(address.address_id)}" aria-pressed="${chosen}" title="${esc([address.title, address.detail].filter(Boolean).join(' '))}">
    <span class="address-card-copy">
      <span class="address-card-place"><strong>${esc(place)}</strong>${address.tag ? `<i>${esc(address.tag)}</i>` : ''}</span>
      ${more ? `<span>${esc(more)}</span>` : ''}
      <small>${esc(who)}</small>
    </span>
    <span class="address-card-mark">${ICONS.check}</span>
  </button>`;
}

function renderAddressPanel() {
  const panel = $('addressPanel');
  panel.classList.toggle('is-open', state.addressOpen);
  panel.inert = !state.addressOpen;
  const reading = state.addressBusy === 'list';
  $('addressRefreshBtn').disabled = Boolean(state.addressBusy);
  $('addressRefreshBtn').classList.toggle('is-spinning', reading);
  // The address used last lies on top of the pile.
  const chosenId = state.savedAddress?.address_id;
  const list = [...(state.addresses || [])].sort((a, b) => (b.address_id === chosenId) - (a.address_id === chosenId));
  const changed = setHTML($('addressList'), reading && !list.length
    ? '<div class="address-card is-blank"></div>'.repeat(3)
    : list.map(addressCardHTML).join(''));
  $('addressList').querySelectorAll('[data-address]').forEach((card) => {
    card.disabled = Boolean(state.addressBusy);
    card.classList.toggle('is-busy', card.dataset.address === state.addressBusy);
  });
  const note = reading ? '正在读取饿了么官方地址…'
    : state.addressBusy ? '正在官方页面上选这个地址…'
      : state.addressNote || (list.length ? '选过的地址会一直用，直到你换' : '');
  $('addressNote').textContent = note;
  return changed;
}

// fanOut deals the cards from one pile, like the collapsed row suggests.
function fanOut() {
  document.querySelectorAll('#addressList .address-card').forEach((card, index) => {
    animate(card, [
      {opacity: index ? 0 : .6, transform: `translateY(${-Math.min(index, 6) * 62}px) scale(${1 - Math.min(index, 3) * .04})`},
      {opacity: 1, transform: 'none'},
    ], {duration: 520, delay: Math.min(index, 6) * 32, fill: 'backwards'});
  });
}

async function readAddresses() {
  if (state.addressBusy) return;
  state.addressBusy = 'list';
  state.addressNote = '';
  renderAddressPanel();
  try {
    const list = await api.ListAddresses();
    state.addresses = list?.addresses || [];
    if (!state.addresses.length) state.addressNote = '官方页面上还没有已存的地址，请先在独立浏览器里新增一个。';
  } catch (error) {
    state.addressNote = error?.message || String(error);
  }
  state.addressBusy = '';
  if (renderAddressPanel()) fanOut();
}

function openAddresses(open) {
  if (state.addressOpen === open) return;
  state.addressOpen = open;
  renderSavedAddress();
  if (!open) {
    $('savedAddressBox').focus({preventScroll: true});
    return;
  }
  $('addressCloseBtn').focus({preventScroll: true});
  if (state.addresses?.length) fanOut();
  else readAddresses();
}

async function chooseAddress(id) {
  if (state.addressBusy) return;
  if (id === state.savedAddress?.address_id && !state.addressNote) {
    openAddresses(false);
    return;
  }
  state.addressBusy = id;
  renderAddressPanel();
  let done = false;
  try {
    const choice = await api.ChooseAddress(id);
    state.savedAddress = choice.saved;
    state.addressNote = choice.applied ? '' : choice.notice;
    state.monitorNote = choice.notice;
    done = choice.applied;
  } catch (error) {
    state.addressNote = '没有换成功：' + (error?.message || String(error));
  }
  state.addressBusy = '';
  renderAll();
  const top = document.querySelector('.address-card.is-chosen');
  if (top?.dataset.address === id) animate(top, [{transform: 'scale(.97)'}, {transform: 'none'}], {duration: 420});
  if (done) {
    await wait(650);
    openAddresses(false);
  }
}

function renderIsland() {
  const tracker = state.tracker;
  const mode = currentMode(tracker);
  const order = tracker?.order || null;
  const activeStage = mode === 'order' ? order.stage : -1;
  const delivered = mode === 'order' && order.stage >= 5;
  const ended = mode === 'order' && order.stage < 0;
  const isNear = mode === 'order' && isNearby(order);

  let tone = 'idle';
  if (mode === 'error') tone = 'error';
  else if (mode === 'pay') tone = 'pay';
  else if (mode === 'login' || mode === 'unread') tone = 'amber';
  else if (delivered) tone = 'green';
  else if (ended) tone = 'muted';
  else if (isNear) tone = 'near';
  else if (mode === 'order') tone = 'orange';

  const emblem = mode === 'order'
    ? (STAGE_ICONS[Math.max(0, Math.min(STAGES.length - 1, order.stage))] || ICONS.bowl)
    : mode === 'pay' ? ICONS.wallet : mode === 'login' ? ICONS.shield
      : mode === 'error' || mode === 'unread' ? ICONS.eye : ICONS.bowl;

  let title = '等待你的下一餐';
  let meta = state.monitoring ? '正在盯着官方页面' : '单击展开，双击回到看板';
  let heroMetric = state.monitoring ? '追踪中' : '待命中';
  let badge = '待命中';

  if (mode === 'order') {
    title = order.raw_status || order.status_label || '配送进行中';
    badge = order.status_label || '进行中';
    const eta = metricETA(order, mode);
    const metaParts = [];
    if (order.rider) metaParts.push(order.rider);
    if (order.eta) metaParts.push(order.eta);
    else if (eta.value && eta.value !== '更新中') metaParts.push(eta.value);
    meta = metaParts.join(' · ') || order.stage_label || '实时同步中';
    if (tracker.alert_problem) meta = '系统通知发不出去，请留意这里';
    if (order.distance) {
      heroMetric = String(order.distance).replace(/^距(?:离)?[你您]?\s*/, '').trim();
    } else if (delivered) {
      heroMetric = '已送达';
    } else if (ended) {
      heroMetric = order.status_label || '已结束';
    } else if (eta.value && eta.value !== '更新中') {
      heroMetric = eta.value;
    } else {
      heroMetric = order.stage_label || '进行中';
    }
  } else if (mode === 'pay') {
    title = '请核对并付款';
    meta = '付款由你亲自完成';
    heroMetric = '待付款';
    badge = '等你付款';
  } else if (mode === 'login') {
    title = '请在浏览器手动登录';
    meta = '独立窗口等待登录';
    heroMetric = '需登录';
    badge = '需要登录';
  } else if (mode === 'error') {
    title = '浏览器连接中断';
    meta = '双击回到看板重新连接';
    heroMetric = '未连接';
    badge = '已断开';
  } else if (mode === 'unread') {
    title = '暂时读不到订单状态';
    meta = '请看独立浏览器里的订单页';
    heroMetric = '待确认';
    badge = '待确认';
  } else if (tracker) {
    title = tracker.page_kind === 'home' ? '饿了么已打开' : `${tracker.page_label || '官方页面'}已连接`;
    meta = '点开订单后自动同步进度';
    heroMetric = '已连接';
    badge = '已连接';
  }

  const stage = $('islandStage');
  const toneBefore = stage.dataset.tone;
  stage.dataset.tone = tone;
  stage.classList.toggle('is-riding', state.monitoring && !tracker?.stale && (activeStage === 2 || activeStage === 4));
  stage.classList.toggle('has-rider', activeStage >= 2);
  stage.style.setProperty('--at', String(journeyStage(activeStage >= 0 ? order : null)));
  if (setHTML($('islandPodIcon'), emblem)) {
    animate($('islandPodIcon'), [{opacity: 0, transform: 'scale(.4) rotate(-20deg)'}, {opacity: 1, transform: 'none'}], {duration: 520});
  }
  const titleBefore = $('islandTitle').renderedText;
  setText($('islandTitle'), title);
  setText($('islandMeta'), meta);
  if (state.windowMode === 'island-side' && Array.from(heroMetric).length > (/[^\x00-\x7f]/.test(heroMetric) ? 4 : 6)) {
    heroMetric = activeStage >= 0 ? SHORT_STAGES[activeStage] : badge; // the vertical form is narrow
  }
  rollText($('islandMetric'), heroMetric);
  $('islandMetric').dataset.tone = tone;
  // A nudge for the moments worth a glance; ordinary readings stay calm.
  if (titleBefore !== undefined && (titleBefore !== title || (toneBefore !== tone && isNear)) && !state.windowMode.startsWith('island-tucked')) {
    animate($('islandShell'), [{transform: 'none'}, {transform: 'scale(1.035, 1.05)', offset: .3}, {transform: 'none'}], {duration: 620});
  }

  setText($('islandCardTitle'), title);
  $('islandCardBadge').textContent = badge;
  $('islandCardBadge').dataset.tone = tone;
  $('islandCardRef').textContent = mode === 'order' && order.order_ref ? order.order_ref : '';
  const contentTime = order && tracker.page_loaded_at ? tracker.page_loaded_at : tracker?.updated_at;
  $('islandCardStamp').textContent = tracker?.stale ? '刷新失败' : contentTime ? formatClock(contentTime) : '';

  document.querySelectorAll('#islandRoute .istep').forEach((step, index) => markStep(step, index, activeStage));
  const stats = [metricETA(order, mode), metricRider(order, mode), metricThird(order, mode)];
  [...$('islandStats').children].forEach((el, index) => {
    el.querySelector('.istat-label').textContent = stats[index].label;
    rollText(el.querySelector('.istat-val'), stats[index].value);
  });

  const interrupted = state.monitoring && mode === 'error';
  $('islandTrackBtn').classList.toggle('is-active', state.monitoring && !interrupted);
  $('islandTrackLabel').textContent = interrupted ? '连接中断' : state.monitoring ? `追踪中 ${state.interval}s` : '开启追踪';
  const alertMatch = ALERTS.find(([m]) => m === state.alertDistance) || ALERTS[0];
  $('islandAlertLabel').textContent = alertMatch[0] === 0 ? '仅送达' : alertMatch[0] === 1000 ? '1km提醒' : '500m提醒';
  $('islandAlertBtn').classList.toggle('is-active', state.alertDistance > 0);
  $('islandOrdersLabel').textContent = mode === 'pay' ? '已付款' : '订单';
  $('islandOrdersBtn').title = mode === 'pay' ? '已经付过了（例如在手机上），打开订单看进度' : '打开订单';
}

// applyWindowMode takes the exact form from the backend, such as
// "island-side-left", and the edge if it is known.
function applyWindowMode(mode, dock) {
  const [, form = 'dashboard', edge] = String(mode || '').match(/^(island(?:-expanded|-side|-tucked)?)(?:-(left|right|top))?$/) || [];
  if (dock !== undefined) state.dock = dock;
  else if (form === 'island') state.dock = '';
  else if (edge && edge !== 'top') state.dock = edge;
  const open = form === 'island-expanded';
  state.windowMode = form;
  document.body.dataset.windowMode = form;
  document.body.dataset.edge = edge || state.dock;
  delete document.body.dataset.leaving;
  const stand = $('islandStandBtn');
  setHTML(stand, state.dock ? ICONS.lie : ICONS.stand);
  stand.title = state.dock ? '改回横排' : '改成竖排，贴在屏幕边上';
  stand.setAttribute('aria-label', stand.title);
  $('islandBody').inert = !open;
  const toggle = $('islandExpandBtn');
  toggle.setAttribute('aria-expanded', String(open));
  toggle.setAttribute('aria-label', open ? '收起灵动岛' : '展开灵动岛');
  toggle.title = open ? '收起为胶囊' : '展开快捷卡片';
  renderIsland();
}

let switchCount = 0;
let requestedMode = '';

// switchWindowMode keeps the native window large enough for the animation: it
// grows before the island opens and shrinks only after the island has closed.
async function switchWindowMode(mode, change = () => api.SetWindowMode(mode)) {
  const before = state.windowMode;
  if (mode === before) return;
  const current = switchCount += 1;
  const grows = before === 'island' && mode === 'island-expanded';
  const shrinks = before === 'island-expanded' && mode === 'island' && !state.dock;
  if (!grows && !shrinks) {
    document.body.dataset.leaving = before === 'dashboard' ? 'dashboard' : 'island';
    await wait(150);
  } else if (shrinks) {
    applyWindowMode(mode);
    await wait(ISLAND_COLLAPSE_MS);
  }
  if (current !== switchCount) return;
  requestedMode = mode;
  try {
    const actual = await change();
    if (current === switchCount) applyWindowMode(actual || mode);
  } catch (error) {
    delete document.body.dataset.leaving;
    state.monitorNote = '切换窗口形态失败：' + (error?.message || String(error));
    renderAll();
  }
}

let updateHideTimer = null;

function applyUpdateStatus(info) {
  if (!info) return state.update;
  state.update = {...state.update, ...info};
  if (updateHideTimer) {
    clearTimeout(updateHideTimer);
    updateHideTimer = null;
  }
  if (state.update.state === 'up_to_date') {
    updateHideTimer = setTimeout(() => {
      if (state.update.state === 'up_to_date') {
        state.update = {...state.update, state: 'idle', manual: false};
        renderUpdate();
      }
    }, 2600);
  }
  renderUpdate();
  return state.update;
}

function renderUpdate() {
  const info = state.update || {state: 'idle'};
  const versionBtn = $('versionTag');
  const pill = $('updateBtn');
  const fallback = $('updateReleaseBtn');
  const st = info.state || 'idle';
  const active = st === 'checking' || st === 'downloading' || st === 'verifying' || st === 'applying' || st === 'restarting';

  versionBtn.dataset.keepDisabled = active ? 'true' : '';
  versionBtn.disabled = active;
  if (info.current_version) versionBtn.textContent = info.current_version;

  let showPill = false;
  let showFallback = false;
  let tone = '';
  let text = '';
  let title = '';
  let progress = 0;

  switch (st) {
    case 'checking':
      showPill = Boolean(info.manual);
      tone = 'busy';
      text = '检查更新中…';
      break;
    case 'up_to_date':
      showPill = Boolean(info.manual);
      tone = 'ok';
      text = '已是最新';
      break;
    case 'available':
      showPill = Boolean(info.available);
      tone = 'available';
      text = info.can_auto_apply ? `发现 ${info.latest_version} · 一键更新` : `发现 ${info.latest_version} · 去下载`;
      title = [info.can_auto_apply ? '点击下载、SHA-256 校验并自动重启更新' : '点击打开 GitHub Releases 手动下载', info.notes].filter(Boolean).join('\n');
      break;
    case 'downloading':
      showPill = true;
      tone = 'downloading';
      progress = Math.max(0, Math.min(100, Number(info.progress) || 0));
      text = progress > 0 ? `下载中 ${progress}%` : '下载中…';
      title = `正在下载 ${info.latest_version || '新版本'}`;
      break;
    case 'verifying':
      showPill = true;
      tone = 'busy';
      text = '校验 SHA-256…';
      break;
    case 'applying':
      showPill = true;
      tone = 'busy';
      text = '正在替换程序…';
      break;
    case 'restarting':
      showPill = true;
      tone = 'ok';
      text = '更新完成，正在重启…';
      break;
    case 'error':
      showPill = Boolean(info.manual || info.available);
      showFallback = showPill;
      tone = 'error';
      text = info.available ? '更新失败 · 重试' : '检查失败 · 重试';
      title = info.error || '更新失败，可重试或打开发布页';
      break;
  }

  pill.hidden = !showPill;
  fallback.hidden = !showFallback;
  pill.dataset.tone = tone;
  pill.style.setProperty('--progress', `${progress}%`);
  pill.title = title;
  pill.dataset.keepDisabled = active || st === 'up_to_date' ? 'true' : '';
  pill.disabled = active || st === 'up_to_date';
  if (showPill) {
    const icon = st === 'available' ? ICONS.download : st === 'up_to_date' || st === 'restarting' ? ICONS.check : '';
    setHTML(pill, `${icon}<span>${esc(text)}</span>`);
  }
}

async function triggerUpdateCheck() {
  const st = state.update?.state;
  if (st === 'checking' || st === 'downloading' || st === 'verifying' || st === 'applying' || st === 'restarting') return;
  if (typeof window.go?.main?.App?.CheckForUpdate === 'function' || !native) {
    try {
      const result = await api.CheckForUpdate();
      if (result) applyUpdateStatus(result);
    } catch (error) {
      applyUpdateStatus({state: 'error', manual: true, error: error?.message || String(error)});
    }
  }
}

async function triggerUpdateAction() {
  const info = state.update || {};
  const st = info.state;
  if (st === 'checking' || st === 'downloading' || st === 'verifying' || st === 'applying' || st === 'restarting' || st === 'up_to_date') return;
  if (st === 'error' && !info.available) {
    await triggerUpdateCheck();
    return;
  }
  if (!info.can_auto_apply) {
    api.OpenReleasesPage?.();
    return;
  }
  if (typeof window.go?.main?.App?.ApplyUpdate === 'function' || !native) {
    try {
      const result = await api.ApplyUpdate();
      if (result) applyUpdateStatus(result);
    } catch (error) {
      applyUpdateStatus({...info, state: 'error', manual: true, error: error?.message || String(error)});
    }
  }
}

function renderAll() {
  if (state.windowMode) document.body.dataset.windowMode = state.windowMode;
  renderTracker();
  renderAgent();
  renderSavedAddress();
  renderNote();
  renderIsland();
  renderUpdate();
}

async function withBusy(key, button, action) {
  if (state.busy) return;
  state.busy = key;
  if (button) {
    button.dataset.busy = 'true';
    button.disabled = true;
  }
  try {
    await action();
  } catch (error) {
    state.monitorNote = '操作没有完成：' + (error?.message || String(error));
    renderAll();
  } finally {
    state.busy = '';
    if (button) {
      delete button.dataset.busy;
      button.disabled = false;
    }
    renderAll();
  }
}

function openHome() {
  const btn = $('openHomeBtn');
  return withBusy('home', btn, async () => {
    resetHistory();
    state.monitorNote = '正在打开独立浏览器窗口…';
    renderTracker();
    const tracker = await api.OpenEleme();
    state.tracker = null;
    applyTracker(tracker);
    state.monitorNote = tracker?.page_kind === 'login' ? '请在独立浏览器中手动登录' : '已连接到饿了么官方页面';
  });
}

function openOrders() {
  const btn = $('openOrdersBtn');
  return withBusy('orders', btn, async () => {
    resetHistory();
    state.monitorNote = '正在打开官方订单页…';
    renderTracker();
    const tracker = await api.OpenOrders();
    state.tracker = null;
    applyTracker(tracker);
    state.monitorNote = tracker?.page_kind === 'login' ? '请先完成手动登录，再打开订单' : '已读取官方订单页';
  });
}

function goPay() {
  return withBusy('pay', null, async () => {
    try {
      await api.ShowBrowser();
      state.monitorNote = '付款窗口已在最前面，请核对后付款';
    } catch (error) {
      if (state.windowMode !== 'dashboard') await switchWindowMode('dashboard'); // the island has no room to say why
      throw error;
    }
  });
}

function toggleMonitor() {
  const btn = $('monitorBtn');
  return withBusy('monitor', btn, async () => {
    if (state.monitoring) {
      state.monitorNote = await api.StopMonitoring();
      state.monitoring = false;
    } else {
      resetHistory();
      state.monitorNote = await api.StartMonitoring(state.interval);
      state.monitoring = true;
      state.everMonitored = true;
      if (native) {
        // The first snapshot normally arrives from the backend event within a
        // second; render the enabled state immediately.
        renderAll();
      } else {
        applyTracker(state.demoTracker);
      }
    }
  });
}

async function copyCommand() {
  const text = state.mcpCommand || $('mcpCommand').textContent;
  try {
    await navigator.clipboard.writeText(text);
  } catch (error) {
    const area = document.createElement('textarea');
    area.value = text;
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    document.execCommand('copy');
    area.remove();
  }
  state.copied = true;
  renderAgent();
  setTimeout(() => { state.copied = false; renderAgent(); }, 1600);
}

$('openHomeBtn').addEventListener('click', () => (currentMode(state.tracker) === 'pay' ? goPay() : openHome()));
document.querySelectorAll('[data-pay]').forEach((button) => button.addEventListener('click', goPay));
$('openOrdersBtn').addEventListener('click', openOrders);
$('monitorBtn').addEventListener('click', toggleMonitor);
$('copyBtn').addEventListener('click', copyCommand);
$('noteChips').addEventListener('click', (event) => {
  const chip = event.target.closest('[data-note]');
  if (!chip) return;
  const phrase = chip.dataset.note;
  const parts = noteParts($('noteInput').value);
  changeNote((parts.includes(phrase) ? parts.filter((part) => part !== phrase) : [...parts, phrase]).join('，'));
});
$('noteClearBtn').addEventListener('click', () => changeNote(''));
$('noteInput').addEventListener('input', () => { state.noteError = ''; renderNote(); });
$('noteInput').addEventListener('change', (event) => saveNote(event.target.value));
$('noteInput').addEventListener('keydown', (event) => {
  // Enter that confirms Chinese input does not end the note.
  if (event.key !== 'Enter' || event.isComposing) return;
  event.preventDefault();
  event.target.blur();
});
$('versionTag').addEventListener('click', triggerUpdateCheck);
$('updateBtn').addEventListener('click', triggerUpdateAction);
$('updateReleaseBtn').addEventListener('click', () => api.OpenReleasesPage?.());
$('savedAddressBox').addEventListener('click', () => openAddresses(true));
$('addressCloseBtn').addEventListener('click', () => openAddresses(false));
$('addressRefreshBtn').addEventListener('click', readAddresses);
$('addressList').addEventListener('click', (event) => {
  const card = event.target.closest('[data-address]');
  if (card) chooseAddress(card.dataset.address);
});
$('addressPanel').addEventListener('keydown', (event) => {
  if (event.key === 'Escape') openAddresses(false);
});
$('toIslandBtn').addEventListener('click', () => switchWindowMode('island'));
$('winMinBtn').addEventListener('click', () => api.MinimizeWindow?.());
$('winCloseBtn').addEventListener('click', () => api.CloseWindow?.());
$('islandExpandBtn').addEventListener('click', () => switchWindowMode(state.windowMode === 'island-expanded' ? 'island' : 'island-expanded'));
$('islandStandBtn').addEventListener('click', () => switchWindowMode('', () => api.SetIslandVertical(!state.dock)));
$('islandTuckBtn').addEventListener('click', () => switchWindowMode('island-tucked'));
$('islandHandle').addEventListener('click', () => switchWindowMode('island'));
$('islandFullBtn').addEventListener('click', () => switchWindowMode('dashboard'));
$('islandExpandFullBtn').addEventListener('click', () => switchWindowMode('dashboard'));
$('islandCloseBtn').addEventListener('click', () => api.CloseWindow?.());
$('islandHead').addEventListener('mousedown', (event) => {
  // The window system does the dragging; the backend looks where it ends.
  if (event.button === 0 && !event.target.closest('button')) api.IslandGrabbed();
});
$('islandHead').addEventListener('click', (event) => {
  if (!event.target.closest('button') && (state.windowMode === 'island' || state.windowMode === 'island-side')) switchWindowMode('island-expanded');
});
$('islandHead').addEventListener('dblclick', (event) => {
  if (!event.target.closest('button')) switchWindowMode('dashboard');
});
$('islandTrackBtn').addEventListener('click', toggleMonitor);
$('islandOrdersBtn').addEventListener('click', openOrders);
$('islandAlertBtn').addEventListener('click', async () => {
  if (state.busy) return;
  const order = ALERTS.map(([m]) => m);
  const idx = order.indexOf(state.alertDistance);
  const next = order[(idx + 1) % order.length];
  try {
    await api.SetAlertDistance(next);
    state.alertDistance = next;
  } catch (error) {
    state.monitorNote = '设置通知失败：' + (error?.message || String(error));
  }
  renderAll();
});
$('intervalOptions').addEventListener('click', async (event) => {
  const chip = event.target.closest('[data-interval]');
  if (!chip || state.busy) return;
  const next = Number(chip.dataset.interval);
  if (![3, 5, 10].includes(next) || next === state.interval) return;
  state.interval = next;
  if (state.monitoring) {
    try {
      state.monitorNote = await api.StartMonitoring(next);
    } catch (error) {
      state.monitorNote = '调整频率失败：' + (error?.message || String(error));
    }
  }
  renderAll();
});

$('alertOptions').addEventListener('click', async (event) => {
  const chip = event.target.closest('[data-alert]');
  if (!chip || state.busy) return;
  const next = Number(chip.dataset.alert);
  if (next === state.alertDistance) return;
  try {
    await api.SetAlertDistance(next);
    state.alertDistance = next;
  } catch (error) {
    state.monitorNote = '设置通知失败：' + (error?.message || String(error));
  }
  renderAll();
});

function applyMonitoringState(info) {
  if (!info) return;
  if (typeof info.interval === 'number' && [3, 5, 10].includes(info.interval)) {
    state.interval = info.interval;
  }
  state.monitoring = Boolean(info.active);
  if (state.monitoring) state.everMonitored = true;
  if (info.note) state.monitorNote = info.note;
  renderAll();
}

if (native) {
  EventsOn('eleme-tracker', (tracker) => {
    // Failures are rendered too: an old status must never look like a live one.
    applyTracker(tracker);
  });
  EventsOn('eleme-monitoring', (info) => {
    applyMonitoringState(info);
  });
  EventsOn('eleme-paid', () => {
    if (state.windowMode === 'dashboard' || state.windowMode === 'island-expanded') switchWindowMode('island');
  });
  EventsOn('eleme-window-mode', (mode, dock) => {
    // Another process may switch the form too; that cancels a switch under way.
    if (mode !== requestedMode) switchCount += 1;
    requestedMode = mode;
    applyWindowMode(mode, dock);
  });
  EventsOn('eleme-update', (info) => {
    applyUpdateStatus(info);
  });
  if (typeof window.go?.main?.App?.GetUpdateStatus === 'function') {
    api.GetUpdateStatus().then((info) => {
      applyUpdateStatus(info);
    }).catch(() => {});
  }
  api.GetMCPCommand().then((command) => {
    state.mcpCommand = command || '';
    renderAgent();
  }).catch(() => {});
  api.GetAlertDistance().then((metres) => {
    state.alertDistance = metres || 0;
    renderAll();
  }).catch(() => {});
  if (typeof window.go?.main?.App?.GetMonitoringState === 'function') {
    api.GetMonitoringState().then((info) => {
      applyMonitoringState(info);
    }).catch(() => {});
  }
  if (typeof window.go?.main?.App?.GetWindowMode === 'function') {
    api.GetWindowMode().then((mode) => {
      applyWindowMode(mode);
    }).catch(() => applyWindowMode('dashboard'));
  } else {
    applyWindowMode('dashboard');
  }
  api.GetOrderNote().then((note) => {
    state.note = note || '';
    $('noteInput').value = state.note;
    renderNote();
  }).catch(() => {});
  api.GetSavedAddress().then((address) => {
    state.savedAddress = address || null;
    renderSavedAddress();
  }).catch(() => {});
}

if (!native) {
  $('noteInput').value = state.note;
  state.mcpCommand = await api.GetMCPCommand();
  applyWindowMode(state.windowMode);
  applyTracker(state.demoTracker);
  let step = demoStep;
  const playing = urlParams.get('demo') === 'play';
  setInterval(() => {
    if (!state.monitoring || demoUnread || demoPay) return;
    if (playing) step = (step + 1) % DEMO_ORDERS.length;
    applyTracker({...state.demoTracker, order: DEMO_ORDERS[step], updated_at: demoNow()});
  }, playing ? 4000 : state.interval * 1000);
}

const segments = new ResizeObserver((entries) => entries.forEach((entry) => placeThumb(entry.target)));
document.querySelectorAll('.segment').forEach((segment) => segments.observe(segment));


renderAll();
