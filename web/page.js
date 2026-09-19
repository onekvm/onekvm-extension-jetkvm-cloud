(() => {
  const runtime = window.OneKVMPluginUI.v1
  const { computed, defineComponent, h, onBeforeUnmount, onMounted, shallowRef } = runtime.vue
  const { NAlert, NButton, NInput, NSelect, NSpin, NSwitch, NTag, useDialog, useMessage } = runtime.naive
  const labels = runtime.i18n.createMessages({
    'zh-TW': {
      intro: '以 JetKVM Cloud 協定將此裝置連線到官方服務或相容的自架端點。雲端只能建立經使用者身份驗證的 WebRTC 工作階段。',
      status: '連線狀態', online: '已連線', offline: '未連線', adopted: '已認領', notAdopted: '尚未認領',
      deviceId: '裝置 ID', endpoint: 'API 端點', lastConnected: '最近連線', never: '從未', refresh: '重新整理',
      endpointSettings: 'Cloud 端點', enabled: '啟用 JetKVM Cloud', endpointMode: '端點模式', official: 'JetKVM 官方', custom: '自訂',
      apiUrl: 'API URL', appUrl: 'App URL', httpsOnly: '必須是沒有路徑、查詢參數或登入資訊的 HTTPS origin。',
      save: '儲存設定', saved: 'JetKVM Cloud 設定已儲存。', adoption: '裝置認領',
      adoptionHint: '認領會離開 OneKVM 並前往 JetKVM 的 Google 登入頁。一次性回呼只在 10 分鐘內有效。',
      adopt: '使用 JetKVM 帳號認領', openCloud: '開啟 JetKVM Cloud', disconnect: '解除認領',
      disconnectTitle: '解除 JetKVM Cloud 認領？', disconnectBody: '裝置會從目前的 JetKVM Cloud 帳號移除，並刪除本機 cloud token。', confirm: '解除認領', cancel: '取消',
      disconnected: '已解除 JetKVM Cloud 認領。', invalidEndpoint: '請輸入有效的 HTTPS API 與 App origin。',
    },
    zh: {
      intro: '以 JetKVM Cloud 协议将此设备连接到官方服务或兼容的自托管端点。云端只能建立经过用户身份验证的 WebRTC 会话。',
      status: '连接状态', online: '已连接', offline: '未连接', adopted: '已认领', notAdopted: '尚未认领',
      deviceId: '设备 ID', endpoint: 'API 端点', lastConnected: '最近连接', never: '从未', refresh: '刷新',
      endpointSettings: 'Cloud 端点', enabled: '启用 JetKVM Cloud', endpointMode: '端点模式', official: 'JetKVM 官方', custom: '自定义',
      apiUrl: 'API URL', appUrl: 'App URL', httpsOnly: '必须是没有路径、查询参数或登录信息的 HTTPS origin。',
      save: '保存设置', saved: 'JetKVM Cloud 设置已保存。', adoption: '设备认领',
      adoptionHint: '认领会离开 OneKVM 并前往 JetKVM 的 Google 登录页。一次性回调只在 10 分钟内有效。',
      adopt: '使用 JetKVM 账号认领', openCloud: '打开 JetKVM Cloud', disconnect: '解除认领',
      disconnectTitle: '解除 JetKVM Cloud 认领？', disconnectBody: '设备会从当前 JetKVM Cloud 账号移除，并删除本地 cloud token。', confirm: '解除认领', cancel: '取消',
      disconnected: '已解除 JetKVM Cloud 认领。', invalidEndpoint: '请输入有效的 HTTPS API 与 App origin。',
    },
    en: {
      intro: 'Connect this device to the official service or a compatible self-hosted endpoint using the JetKVM Cloud protocol. The cloud can only create WebRTC sessions after user identity verification.',
      status: 'Connection status', online: 'Online', offline: 'Offline', adopted: 'Adopted', notAdopted: 'Not adopted',
      deviceId: 'Device ID', endpoint: 'API endpoint', lastConnected: 'Last connected', never: 'Never', refresh: 'Refresh',
      endpointSettings: 'Cloud endpoint', enabled: 'Enable JetKVM Cloud', endpointMode: 'Endpoint mode', official: 'JetKVM official', custom: 'Custom',
      apiUrl: 'API URL', appUrl: 'App URL', httpsOnly: 'Use a HTTPS origin without a path, query, or embedded credentials.',
      save: 'Save settings', saved: 'JetKVM Cloud settings saved.', adoption: 'Device adoption',
      adoptionHint: 'Adoption leaves OneKVM for JetKVM’s Google sign-in. The one-time callback remains valid for 10 minutes.',
      adopt: 'Adopt with JetKVM account', openCloud: 'Open JetKVM Cloud', disconnect: 'Disconnect',
      disconnectTitle: 'Disconnect JetKVM Cloud?', disconnectBody: 'The device will be removed from the current JetKVM Cloud account and its local cloud token will be deleted.', confirm: 'Disconnect', cancel: 'Cancel',
      disconnected: 'JetKVM Cloud was disconnected.', invalidEndpoint: 'Enter valid HTTPS API and app origins.',
    },
  })

  const endpointOptions = computed(() => [
    { label: labels.official, value: 'official' },
    { label: labels.custom, value: 'custom' },
  ])

  const ConnectionStatus = defineComponent({
    name: 'JetKVMConnectionStatus',
    props: {
      status: { type: Object, required: true },
      loading: { type: Boolean, default: false },
    },
    emits: ['refresh'],
    setup(props, { emit }) {
      const row = (label, value, code = false) => h('div', { class: 'jk-status-value' }, [
        h('span', { class: 'jk-label' }, label),
        h(code ? 'code' : 'span', { class: code ? 'jk-code' : 'jk-value' }, value || '—'),
      ])
      return () => h('article', { class: 'jk-panel jk-status-panel' }, [
        h('div', { class: 'jk-panel-heading' }, [
          h('div', { class: 'jk-status-title' }, [
            h('strong', labels.status),
            h('div', { class: 'jk-tags' }, [
              h(NTag, { type: props.status.connected ? 'success' : 'default', bordered: false, size: 'small' }, { default: () => props.status.connected ? labels.online : labels.offline }),
              h(NTag, { type: props.status.adopted ? 'info' : 'warning', bordered: false, size: 'small' }, { default: () => props.status.adopted ? labels.adopted : labels.notAdopted }),
            ]),
          ]),
          h(NButton, { secondary: true, size: 'small', loading: props.loading, onClick: () => emit('refresh') }, { default: () => labels.refresh }),
        ]),
        h('div', { class: 'jk-status-grid' }, [
          row(labels.deviceId, props.status.device_id, true),
          row(labels.endpoint, props.status.api_url, true),
          row(labels.lastConnected, props.status.last_connected_at ? new Date(props.status.last_connected_at).toLocaleString() : labels.never),
        ]),
      ])
    },
  })

  const EndpointFields = defineComponent({
    name: 'JetKVMEndpointFields',
    props: {
      serviceEnabled: { type: Boolean, required: true },
      endpointMode: { type: String, required: true },
      apiUrl: { type: String, required: true },
      appUrl: { type: String, required: true },
      disabled: { type: Boolean, default: false },
    },
    emits: ['update:serviceEnabled', 'update:endpointMode', 'update:apiUrl', 'update:appUrl'],
    setup(props, { emit }) {
      return () => h('article', { class: 'jk-panel jk-endpoints' }, [
        h('strong', labels.endpointSettings),
        h('label', { class: 'jk-switch-row' }, [
          h('span', labels.enabled),
          h(NSwitch, { value: props.serviceEnabled, disabled: props.disabled, 'onUpdate:value': (value) => emit('update:serviceEnabled', value) }),
        ]),
        h('div', { class: 'jk-fields' }, [
          h('label', { class: 'jk-field' }, [
            h('span', labels.endpointMode),
            h(NSelect, { value: props.endpointMode, options: endpointOptions.value, disabled: props.disabled, 'onUpdate:value': (value) => emit('update:endpointMode', value || 'official') }),
          ]),
          props.endpointMode === 'custom' ? h('label', { class: 'jk-field' }, [
            h('span', labels.apiUrl),
            h(NInput, { value: props.apiUrl, placeholder: 'https://api.example.com', disabled: props.disabled, 'onUpdate:value': (value) => emit('update:apiUrl', value) }),
          ]) : null,
          props.endpointMode === 'custom' ? h('label', { class: 'jk-field' }, [
            h('span', labels.appUrl),
            h(NInput, { value: props.appUrl, placeholder: 'https://app.example.com', disabled: props.disabled, 'onUpdate:value': (value) => emit('update:appUrl', value) }),
          ]) : null,
        ]),
        props.endpointMode === 'custom' ? h('small', { class: 'jk-help' }, labels.httpsOnly) : null,
      ])
    },
  })

  const AdoptionActions = defineComponent({
    name: 'JetKVMAdoptionActions',
    props: {
      adopted: { type: Boolean, default: false },
      appUrl: { type: String, default: '' },
      busy: { type: String, default: '' },
      disabled: { type: Boolean, default: false },
    },
    emits: ['adopt', 'disconnect'],
    setup(props, { emit }) {
      return () => h('article', { class: 'jk-panel jk-adoption' }, [
        h('div', { class: 'jk-adoption-copy' }, [h('strong', labels.adoption), h('p', labels.adoptionHint)]),
        h('div', { class: 'jk-actions' }, [
          props.adopted && props.appUrl ? h(NButton, { tag: 'a', href: props.appUrl, target: '_blank', rel: 'noopener noreferrer', secondary: true, disabled: props.disabled }, { default: () => labels.openCloud }) : null,
          props.adopted
            ? h(NButton, { type: 'error', secondary: true, loading: props.busy === 'disconnect', disabled: props.disabled, onClick: () => emit('disconnect') }, { default: () => labels.disconnect })
            : h(NButton, { type: 'primary', loading: props.busy === 'adopt', disabled: props.disabled, onClick: () => emit('adopt') }, { default: () => labels.adopt }),
        ]),
      ])
    },
  })

  const Page = defineComponent({
    name: 'JetKVMCloudPage',
    props: { host: { type: Object, required: true } },
    setup(props) {
      const initial = props.host.extension.value.settings
      const serviceEnabled = shallowRef(initial.service_enabled !== false)
      const endpointMode = shallowRef(String(initial.endpoint_mode || 'official'))
      const apiUrl = shallowRef(String(initial.custom_api_url || ''))
      const appUrl = shallowRef(String(initial.custom_app_url || ''))
      const status = shallowRef({ state: labels.offline, connected: false, adopted: false, device_id: '', api_url: '', app_url: '', last_error: '' })
      const loading = shallowRef(false)
      const busy = shallowRef('')
      const error = shallowRef('')
      const saved = shallowRef('')
      const message = useMessage()
      const dialog = useDialog()
      let timer = null

      const snapshot = () => JSON.stringify([serviceEnabled.value, endpointMode.value, apiUrl.value.trim(), appUrl.value.trim()])
      saved.value = snapshot()
      const dirty = computed(() => snapshot() !== saved.value)
      const validOrigin = (raw) => {
        try {
          const parsed = new URL(raw)
          return parsed.protocol === 'https:' && parsed.username === '' && parsed.password === '' && parsed.pathname === '/' && parsed.search === '' && parsed.hash === ''
        } catch (_) { return false }
      }
      const valid = computed(() => endpointMode.value === 'official' || (validOrigin(apiUrl.value.trim()) && validOrigin(appUrl.value.trim())))
      const blocked = computed(() => Boolean(busy.value))

      const unregister = props.host.registerSettings({
        dirty, valid, showHostActions: false,
        collect: () => ({ service_enabled: serviceEnabled.value, endpoint_mode: endpointMode.value, custom_api_url: apiUrl.value.trim(), custom_app_url: appUrl.value.trim() }),
        reset: (settings) => {
          serviceEnabled.value = settings.service_enabled !== false
          endpointMode.value = String(settings.endpoint_mode || 'official')
          apiUrl.value = String(settings.custom_api_url || '')
          appUrl.value = String(settings.custom_app_url || '')
          saved.value = snapshot()
        },
      })

      const unwrap = (value) => value && typeof value === 'object' && value.response ? value.response : value

      async function refresh(showSpinner = false) {
        if (loading.value) return
        loading.value = true
        if (showSpinner) busy.value = 'refresh'
        try {
          status.value = unwrap(await props.host.invoke('status')) || status.value
          error.value = status.value.last_error || ''
        } catch (reason) {
          error.value = reason instanceof Error ? reason.message : String(reason)
        } finally {
          loading.value = false
          if (busy.value === 'refresh') busy.value = ''
        }
      }

      async function saveSettings(showNotice = true) {
        if (!valid.value) { error.value = labels.invalidEndpoint; return false }
        if (!dirty.value) return true
        const savedOK = await props.host.saveSettings()
        if (savedOK) {
          saved.value = snapshot()
          if (showNotice) message.success(labels.saved)
        }
        return savedOK
      }

      async function beginAdoption() {
        if (busy.value || !(await saveSettings(false))) return
        busy.value = 'adopt'
        try {
          const result = unwrap(await props.host.invoke('begin_adoption', { origin: window.location.origin }))
          if (!result || !result.form_action || !result.fields) throw new Error('Invalid adoption response')
          const form = document.createElement('form')
          form.method = 'POST'
          form.action = result.form_action
          for (const [name, value] of Object.entries(result.fields)) {
            const input = document.createElement('input')
            input.type = 'hidden'; input.name = name; input.value = String(value); form.appendChild(input)
          }
          form.hidden = true
          document.body.appendChild(form)
          form.submit()
        } catch (reason) {
          error.value = reason instanceof Error ? reason.message : String(reason)
          busy.value = ''
        }
      }

      function confirmDisconnect() {
        dialog.warning({
          title: labels.disconnectTitle,
          content: labels.disconnectBody,
          positiveText: labels.confirm,
          negativeText: labels.cancel,
          async onPositiveClick() {
            busy.value = 'disconnect'
            try {
              await props.host.invoke('disconnect')
              message.success(labels.disconnected)
              await refresh()
            } catch (reason) {
              error.value = reason instanceof Error ? reason.message : String(reason)
            } finally { busy.value = '' }
          },
        })
      }

      onMounted(() => { void refresh(true); timer = window.setInterval(() => { void refresh(false) }, 5000) })
      onBeforeUnmount(() => { unregister(); if (timer !== null) window.clearInterval(timer) })

      return () => h('section', { class: 'jk-page' }, [
        h('p', { class: 'jk-intro' }, labels.intro),
        error.value ? h(NAlert, { type: 'error', showIcon: false, closable: true, onClose: () => { error.value = '' } }, { default: () => error.value }) : null,
        h(NSpin, { show: loading.value && busy.value === 'refresh' }, { default: () => h(ConnectionStatus, { status: status.value, loading: busy.value === 'refresh', onRefresh: () => refresh(true) }) }),
        h(EndpointFields, {
          serviceEnabled: serviceEnabled.value, endpointMode: endpointMode.value, apiUrl: apiUrl.value, appUrl: appUrl.value, disabled: Boolean(busy.value),
          'onUpdate:serviceEnabled': (value) => { serviceEnabled.value = value },
          'onUpdate:endpointMode': (value) => { endpointMode.value = value },
          'onUpdate:apiUrl': (value) => { apiUrl.value = value },
          'onUpdate:appUrl': (value) => { appUrl.value = value },
        }),
        h('div', { class: 'jk-save' }, [h(NButton, { type: 'primary', loading: busy.value === 'save', disabled: !dirty.value || !valid.value || Boolean(busy.value), onClick: async () => { busy.value = 'save'; try { await saveSettings() } finally { busy.value = '' } } }, { default: () => labels.save })]),
        h(AdoptionActions, { adopted: status.value.adopted, appUrl: status.value.app_url, busy: busy.value, disabled: blocked.value || !valid.value || (!status.value.adopted && !serviceEnabled.value), onAdopt: beginAdoption, onDisconnect: confirmDisconnect }),
      ])
    },
  })

  runtime.register('cloud-jetkvm', {
    apiVersion: 1,
    component: Page,
    styles: [`
      .jk-page { display: grid; gap: 12px; }
      .jk-intro { max-width: 62rem; margin: 0; color: var(--n-text-color-3, #888); font-size: 13px; line-height: 1.55; text-wrap: pretty; }
      .jk-panel { display: grid; gap: 14px; padding: 16px; border: 1px solid var(--n-border-color, rgba(128,128,128,.24)); border-radius: 8px; }
      .jk-panel-heading, .jk-status-title, .jk-switch-row, .jk-actions { display: flex; align-items: center; gap: 12px; }
      .jk-panel-heading, .jk-switch-row { justify-content: space-between; }
      .jk-status-title { flex-wrap: wrap; }
      .jk-tags, .jk-actions { display: flex; flex-wrap: wrap; gap: 8px; }
      .jk-status-grid { display: grid; gap: 12px; grid-template-columns: repeat(3, minmax(0, 1fr)); }
      .jk-status-value { min-width: 0; display: grid; align-content: start; gap: 3px; }
      .jk-label, .jk-help { color: var(--n-text-color-3, #888); font-size: 12px; }
      .jk-value, .jk-code { overflow-wrap: anywhere; color: var(--n-text-color-1, inherit); font-size: 13px; font-weight: 500; }
      .jk-code { font-family: var(--onekvm-font-mono, ui-monospace, "SFMono-Regular", Menlo, Consolas, monospace); font-feature-settings: "tnum" 1, "zero" 1; font-variant-numeric: tabular-nums slashed-zero; }
      .jk-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
      .jk-field { min-width: 0; display: grid; gap: 7px; }
      .jk-field:first-child { grid-column: 1 / -1; }
      .jk-adoption { grid-template-columns: minmax(0, 1fr) auto; align-items: center; }
      .jk-adoption-copy { display: grid; gap: 5px; }
      .jk-adoption-copy p { margin: 0; color: var(--n-text-color-3, #888); font-size: 13px; line-height: 1.5; text-wrap: pretty; }
      .jk-save { display: flex; justify-content: flex-end; }
      @media (max-width: 719px) {
        .jk-status-grid, .jk-fields, .jk-adoption { grid-template-columns: minmax(0, 1fr); }
        .jk-panel-heading { align-items: flex-start; }
        .jk-actions { justify-content: flex-start; }
      }
    `],
  })
})()
