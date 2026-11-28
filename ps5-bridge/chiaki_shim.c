#include "chiaki_shim.h"

#include <chiaki/common.h>
#include <chiaki/session.h>
#include <chiaki/discovery.h>
#include <chiaki/regist.h>
#include <chiaki/controller.h>
#include <chiaki/log.h>

#include <stdlib.h>
#include <string.h>
#include <stdio.h>

#ifdef _WIN32
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#define beam_sleep_ms(ms) Sleep(ms)
#else
#include <arpa/inet.h>
#include <netdb.h>
#include <unistd.h>
#define beam_sleep_ms(ms) usleep((ms) * 1000)
#endif

// Go callbacks exported from chiaki.go
extern void goChiakiVideoSample(uintptr_t handle_id, void *buf, int size);
extern void goChiakiAudioFrame(uintptr_t handle_id, void *buf, int size);
extern void goChiakiEvent(uintptr_t handle_id, int event_type, int quit_reason, char *reason_str);
extern void goChiakiLog(int level, char *msg);

static void log_cb(ChiakiLogLevel level, const char *msg, void *user)
{
	(void)user;
	goChiakiLog((int)level, (char *)msg);
}

static ChiakiLog g_log;
static int g_inited = 0;

int beam_chiaki_global_init(void)
{
	if (g_inited) return 0;
	ChiakiErrorCode err = chiaki_lib_init();
	if (err != CHIAKI_ERR_SUCCESS) return (int)err;
	chiaki_log_init(&g_log, CHIAKI_LOG_ERROR | CHIAKI_LOG_WARNING, log_cb, NULL);
	g_inited = 1;
	return 0;
}

typedef struct probe_ctx {
	const char *match_host_id;
	beam_ps5_probe_result_t res;
	int found;
} probe_ctx_t;

static void copy_str(char *dst, size_t n, const char *src)
{
	if (!src) { dst[0] = 0; return; }
	strncpy(dst, src, n - 1);
	dst[n - 1] = 0;
}

static void probe_cb(ChiakiDiscoveryHost *host, void *user)
{
	probe_ctx_t *ctx = (probe_ctx_t *)user;
	if (!host) return;
	int is_ps5 = chiaki_discovery_host_is_ps5(host) ? 1 : 0;
	if (!is_ps5) return;
	if (ctx->found && ctx->match_host_id && ctx->match_host_id[0]) {
		// Already matched the requested console
		if (strcmp(ctx->res.host_id, ctx->match_host_id) == 0) return;
	}
	ctx->res.state = (int)host->state;
	ctx->res.is_ps5 = is_ps5;
	copy_str(ctx->res.host_addr, sizeof(ctx->res.host_addr), host->host_addr);
	copy_str(ctx->res.host_name, sizeof(ctx->res.host_name), host->host_name);
	copy_str(ctx->res.host_id, sizeof(ctx->res.host_id), host->host_id);
	copy_str(ctx->res.host_type, sizeof(ctx->res.host_type), host->host_type);
	ctx->found = 1;
}

int beam_chiaki_probe(const char *target_host, const char *match_host_id, int timeout_ms, beam_ps5_probe_result_t *out)
{
	memset(out, 0, sizeof(*out));
	if (beam_chiaki_global_init() != 0) return -1;

	ChiakiDiscovery disc;
	if (chiaki_discovery_init(&disc, &g_log, AF_INET) != CHIAKI_ERR_SUCCESS) {
		return -2;
	}

	probe_ctx_t ctx;
	memset(&ctx, 0, sizeof(ctx));
	ctx.match_host_id = match_host_id;

	ChiakiDiscoveryThread thr;
	if (chiaki_discovery_thread_start(&thr, &disc, probe_cb, &ctx) != CHIAKI_ERR_SUCCESS) {
		chiaki_discovery_fini(&disc);
		return -3;
	}

	ChiakiDiscoveryPacket pkt;
	memset(&pkt, 0, sizeof(pkt));
	pkt.cmd = CHIAKI_DISCOVERY_CMD_SRCH;
	pkt.protocol_version = CHIAKI_DISCOVERY_PROTOCOL_VERSION_PS5;

	struct sockaddr_in addr;
	memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_port = htons(CHIAKI_DISCOVERY_PORT_PS5);
	if (target_host && target_host[0]) {
		inet_pton(AF_INET, target_host, &addr.sin_addr);
	} else {
		addr.sin_addr.s_addr = htonl(INADDR_BROADCAST);
	}

	// Send two discovery packets spaced slightly apart for UDP reliability
	chiaki_discovery_send(&disc, &pkt, (struct sockaddr *)&addr, sizeof(addr));
	int waited = 0;
	while (waited < timeout_ms && !ctx.found) {
		beam_sleep_ms(50);
		waited += 50;
		if (waited == 350 && !ctx.found) {
			chiaki_discovery_send(&disc, &pkt, (struct sockaddr *)&addr, sizeof(addr));
		}
	}

	chiaki_discovery_thread_stop(&thr);
	chiaki_discovery_fini(&disc);

	if (ctx.found) {
		*out = ctx.res;
		return 1;
	}
	return 0;
}

int beam_chiaki_wakeup(const char *host, const char *regist_key_hex, int is_ps5)
{
	if (beam_chiaki_global_init() != 0) return -1;
	uint64_t cred = 0;
	if (regist_key_hex && regist_key_hex[0]) {
		cred = strtoull(regist_key_hex, NULL, 16);
	}
	ChiakiErrorCode err = chiaki_discovery_wakeup(&g_log, NULL, host, cred, is_ps5 != 0);
	return (int)err;
}

struct beam_ps5_session {
	ChiakiSession session;
	uintptr_t handle_id;
	int started;
};

static bool video_cb(uint8_t *buf, size_t buf_size, int32_t frames_lost, bool frame_recovered, void *user)
{
	(void)frames_lost;
	(void)frame_recovered;
	beam_ps5_session_t *s = (beam_ps5_session_t *)user;
	if (buf && buf_size > 0) {
		goChiakiVideoSample(s->handle_id, buf, (int)buf_size);
	}
	return true;
}

static void audio_header_cb(ChiakiAudioHeader *header, void *user)
{
	(void)header;
	(void)user;
}

static void audio_frame_cb(uint8_t *buf, size_t buf_size, void *user)
{
	beam_ps5_session_t *s = (beam_ps5_session_t *)user;
	if (buf && buf_size > 0) {
		goChiakiAudioFrame(s->handle_id, buf, (int)buf_size);
	}
}

static void event_cb(ChiakiEvent *ev, void *user)
{
	beam_ps5_session_t *s = (beam_ps5_session_t *)user;
	if (!ev) return;
	if (ev->type == CHIAKI_EVENT_QUIT) {
		const char *rs = ev->quit.reason_str ? ev->quit.reason_str : chiaki_quit_reason_string(ev->quit.reason);
		goChiakiEvent(s->handle_id, (int)ev->type, (int)ev->quit.reason, (char *)rs);
	} else if (ev->type == CHIAKI_EVENT_CONNECTED) {
		goChiakiEvent(s->handle_id, (int)ev->type, 0, "");
	}
}

beam_ps5_session_t *beam_chiaki_session_start(
	uintptr_t handle_id,
	const char *host,
	const uint8_t *regist_key, size_t regist_key_len,
	const uint8_t *morning, size_t morning_len,
	unsigned int width, unsigned int height, unsigned int fps, unsigned int bitrate,
	int is_ps5,
	char *err_buf, size_t err_buf_len)
{
	if (beam_chiaki_global_init() != 0) {
		copy_str(err_buf, err_buf_len, "chiaki_lib_init failed");
		return NULL;
	}

	beam_ps5_session_t *s = (beam_ps5_session_t *)calloc(1, sizeof(beam_ps5_session_t));
	if (!s) {
		copy_str(err_buf, err_buf_len, "out of memory");
		return NULL;
	}
	s->handle_id = handle_id;

	ChiakiConnectInfo info;
	memset(&info, 0, sizeof(info));
	info.ps5 = is_ps5 != 0;
	info.host = host;
	if (regist_key && regist_key_len > 0) {
		size_t n = regist_key_len > CHIAKI_SESSION_AUTH_SIZE ? CHIAKI_SESSION_AUTH_SIZE : regist_key_len;
		memcpy(info.regist_key, regist_key, n);
	}
	if (morning && morning_len > 0) {
		size_t n = morning_len > sizeof(info.morning) ? sizeof(info.morning) : morning_len;
		memcpy(info.morning, morning, n);
	}

	ChiakiVideoResolutionPreset res_preset = height <= 720 ? CHIAKI_VIDEO_RESOLUTION_PRESET_720p : CHIAKI_VIDEO_RESOLUTION_PRESET_1080p;
	ChiakiVideoFPSPreset fps_preset = fps <= 30 ? CHIAKI_VIDEO_FPS_PRESET_30 : CHIAKI_VIDEO_FPS_PRESET_60;
	chiaki_connect_video_profile_preset(&info.video_profile, res_preset, fps_preset);
	if (width > 0) info.video_profile.width = width;
	if (height > 0) info.video_profile.height = height;
	if (fps > 0) info.video_profile.max_fps = fps;
	if (bitrate > 0) info.video_profile.bitrate = bitrate;
	info.video_profile.codec = CHIAKI_CODEC_H264;
	info.video_profile_auto_downgrade = true;
	info.enable_keyboard = false;
	info.enable_dualsense = false;
	info.packet_loss_max = 0.05;
	info.enable_idr_on_fec_failure = true;

	ChiakiErrorCode err = chiaki_session_init(&s->session, &info, &g_log);
	if (err != CHIAKI_ERR_SUCCESS) {
		snprintf(err_buf, err_buf_len, "chiaki_session_init: %s", chiaki_error_string(err));
		free(s);
		return NULL;
	}

	chiaki_session_set_event_cb(&s->session, event_cb, s);
	chiaki_session_set_video_sample_cb(&s->session, video_cb, s);
	ChiakiAudioSink asink;
	memset(&asink, 0, sizeof(asink));
	asink.user = s;
	asink.header_cb = audio_header_cb;
	asink.frame_cb = audio_frame_cb;
	chiaki_session_set_audio_sink(&s->session, &asink);

	err = chiaki_session_start(&s->session);
	if (err != CHIAKI_ERR_SUCCESS) {
		snprintf(err_buf, err_buf_len, "chiaki_session_start: %s", chiaki_error_string(err));
		chiaki_session_fini(&s->session);
		free(s);
		return NULL;
	}
	s->started = 1;
	return s;
}

void beam_chiaki_session_set_controller(
	beam_ps5_session_t *s,
	uint32_t buttons,
	uint8_t l2, uint8_t r2,
	int16_t lx, int16_t ly, int16_t rx, int16_t ry,
	uint8_t touch_active, uint16_t tx, uint16_t ty)
{
	if (!s || !s->started) return;
	ChiakiControllerState st;
	chiaki_controller_state_set_idle(&st);
	st.buttons = buttons;
	st.l2_state = l2;
	st.r2_state = r2;
	st.left_x = lx;
	st.left_y = ly;
	st.right_x = rx;
	st.right_y = ry;
	if (touch_active & 1) {
		chiaki_controller_state_start_touch(&st, tx, ty);
	}
	chiaki_session_set_controller_state(&s->session, &st);
}

void beam_chiaki_session_request_idr(beam_ps5_session_t *s)
{
	if (!s || !s->started) return;
	chiaki_session_request_idr(&s->session);
}

int beam_chiaki_session_goto_bed(beam_ps5_session_t *s)
{
	if (!s || !s->started) return -1;
	return (int)chiaki_session_goto_bed(&s->session);
}

void beam_chiaki_session_stop_and_free(beam_ps5_session_t *s)
{
	if (!s) return;
	if (s->started) {
		chiaki_session_stop(&s->session);
		chiaki_session_join(&s->session);
		s->started = 0;
	}
	chiaki_session_fini(&s->session);
	free(s);
}

typedef struct {
	int done;
	int ok;
	beam_ps5_regist_result_t res;
} regist_wait_t;

static void on_regist_cb(ChiakiRegistEvent *ev, void *user) {
	regist_wait_t *w = (regist_wait_t *)user;
	if (!ev || !w) return;
	if (ev->type == CHIAKI_REGIST_EVENT_TYPE_FINISHED_SUCCESS && ev->registered_host) {
		ChiakiRegisteredHost *h = ev->registered_host;
		memcpy(w->res.regist_key, h->rp_regist_key, 16);
		memcpy(w->res.morning, h->rp_key, 16);
		snprintf(w->res.nickname, sizeof(w->res.nickname), "%s", h->server_nickname);
		snprintf(w->res.mac, sizeof(w->res.mac), "%02x:%02x:%02x:%02x:%02x:%02x",
		         h->server_mac[0], h->server_mac[1], h->server_mac[2],
		         h->server_mac[3], h->server_mac[4], h->server_mac[5]);
		w->ok = 1;
	}
	w->done = 1;
}

int beam_chiaki_regist(const char *host, const uint8_t *account_id, uint32_t pin, int is_ps5,
                       beam_ps5_regist_result_t *out, char *err_buf, size_t err_buf_len) {
	if (!host || !host[0] || !account_id || !out) {
		if (err_buf && err_buf_len) snprintf(err_buf, err_buf_len, "missing host or account id");
		return -1;
	}
	memset(out, 0, sizeof(*out));
	ChiakiLog log;
	chiaki_log_init(&log, CHIAKI_LOG_ERROR | CHIAKI_LOG_WARNING, NULL, NULL);
	ChiakiRegistInfo info;
	memset(&info, 0, sizeof(info));
	info.target = is_ps5 ? CHIAKI_TARGET_PS5_1 : CHIAKI_TARGET_PS4_10;
	info.host = host;
	info.broadcast = false;
	info.psn_online_id = NULL;
	memcpy(info.psn_account_id, account_id, CHIAKI_PSN_ACCOUNT_ID_SIZE);
	info.pin = pin;

	regist_wait_t w;
	memset(&w, 0, sizeof(w));
	ChiakiRegist reg;
	ChiakiErrorCode ec = chiaki_regist_start(&reg, &log, &info, on_regist_cb, &w);
	if (ec != CHIAKI_ERR_SUCCESS) {
		if (err_buf && err_buf_len) snprintf(err_buf, err_buf_len, "chiaki_regist_start: %s", chiaki_error_string(ec));
		return -1;
	}
	for (int i = 0; i < 300 && !w.done; i++) {
#ifdef _WIN32
		Sleep(50);
#else
		usleep(50000);
#endif
	}
	if (!w.done) chiaki_regist_stop(&reg);
	chiaki_regist_fini(&reg);
	if (!w.ok) {
		if (err_buf && err_buf_len) snprintf(err_buf, err_buf_len, "PS5 pairing failed or timed out — check the 8-digit PIN and PSN Account ID");
		return -1;
	}
	*out = w.res;
	return 0;
}
