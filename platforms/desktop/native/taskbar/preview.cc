#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <dwmapi.h>
#include <cstring>
#include <initializer_list>
#include "node_api.h"

// Resolve the stable Node-API from Electron itself. No Electron-version-specific
// node.lib or extra runtime/process is needed by this Windows-only adapter.
#define API_LIST(X) \
 X(napi_create_function) X(napi_set_named_property) X(napi_get_cb_info) \
 X(napi_get_buffer_info) X(napi_get_value_int32) X(napi_get_value_bool) \
 X(napi_create_int32) X(napi_throw_error)
#define DECLARE(name) static decltype(&name) p_##name;
API_LIST(DECLARE)

static napi_value fail(napi_env env, const char* message) {
  p_napi_throw_error(env, nullptr, message); return nullptr;
}
static napi_value result(napi_env env, HRESULT code) {
  napi_value value; p_napi_create_int32(env, static_cast<int32_t>(code), &value); return value;
}
static HWND handle(napi_env env, napi_value value) {
  void* data = nullptr; size_t size = 0;
  if (p_napi_get_buffer_info(env, value, &data, &size) != napi_ok || size != sizeof(HWND)) return nullptr;
  HWND hwnd; std::memcpy(&hwnd, data, sizeof(hwnd));
  DWORD process = 0; GetWindowThreadProcessId(hwnd, &process);
  return IsWindow(hwnd) && process == GetCurrentProcessId() ? hwnd : nullptr;
}
static napi_value configure(napi_env env, napi_callback_info info) {
  size_t count = 2; napi_value args[2]; bool enabled = false;
  p_napi_get_cb_info(env, info, &count, args, nullptr, nullptr);
  if (count != 2) return fail(env, "Expected a window and enabled flag");
  HWND hwnd = handle(env, args[0]);
  if (!hwnd || p_napi_get_value_bool(env, args[1], &enabled) != napi_ok) return fail(env, "Invalid window or enabled flag");
  BOOL flag = enabled;
  HRESULT code = DwmSetWindowAttribute(hwnd, DWMWA_HAS_ICONIC_BITMAP, &flag, sizeof(flag));
  if (SUCCEEDED(code)) code = DwmSetWindowAttribute(hwnd, DWMWA_FORCE_ICONIC_REPRESENTATION, &flag, sizeof(flag));
  return result(env, code);
}
static napi_value invalidate(napi_env env, napi_callback_info info) {
  size_t count = 1; napi_value args[1];
  p_napi_get_cb_info(env, info, &count, args, nullptr, nullptr);
  HWND hwnd = count == 1 ? handle(env, args[0]) : nullptr;
  if (!hwnd) return fail(env, "Invalid window");
  return result(env, DwmInvalidateIconicBitmaps(hwnd));
}
static napi_value toolbarMessage(napi_env env, napi_callback_info) {
  // TaskbarCreated (Explorer restart) and TaskbarButtonCreated (this window's
  // shell surface) are distinct messages. Electron only handles the former.
  return result(env, static_cast<HRESULT>(RegisterWindowMessageW(L"TaskbarButtonCreated")));
}
static napi_value restoreToolbar(napi_env env, napi_callback_info info) {
  size_t count = 1; napi_value args[1];
  p_napi_get_cb_info(env, info, &count, args, nullptr, nullptr);
  HWND hwnd = count == 1 ? handle(env, args[0]) : nullptr;
  if (!hwnd) return fail(env, "Invalid window");
  // Reset Electron's own toolbar registration and restore its stored buttons
  // and callbacks. Target only our process's window, never broadcast to Explorer.
  // Run after TaskbarButtonCreated dispatch; the JS caller defers this call.
  UINT message = RegisterWindowMessageW(L"TaskbarCreated");
  if (!message) return result(env, HRESULT_FROM_WIN32(GetLastError()));
  SendMessageW(hwnd, message, 0, 0);
  return result(env, S_OK);
}
static napi_value bitmap(napi_env env, napi_callback_info info) {
  size_t count = 5; napi_value args[5]; int32_t width = 0, height = 0; bool live = false;
  p_napi_get_cb_info(env, info, &count, args, nullptr, nullptr);
  if (count != 5) return fail(env, "Expected window, dimensions, BGRA bitmap and preview kind");
  HWND hwnd = handle(env, args[0]); void* source = nullptr; size_t size = 0;
  if (!hwnd || p_napi_get_value_int32(env, args[1], &width) != napi_ok ||
      p_napi_get_value_int32(env, args[2], &height) != napi_ok ||
      p_napi_get_value_bool(env, args[4], &live) != napi_ok || width < 1 || height < 1 ||
      width > 2048 || height > 2048 ||
      p_napi_get_buffer_info(env, args[3], &source, &size) != napi_ok ||
      size != static_cast<size_t>(width) * height * 4) return fail(env, "Invalid bitmap");
  BITMAPINFO description = {};
  description.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
  description.bmiHeader.biWidth = width; description.bmiHeader.biHeight = -height;
  description.bmiHeader.biPlanes = 1; description.bmiHeader.biBitCount = 32;
  description.bmiHeader.biCompression = BI_RGB;
  void* pixels = nullptr;
  HBITMAP image = CreateDIBSection(nullptr, &description, DIB_RGB_COLORS, &pixels, nullptr, 0);
  if (!image) return fail(env, "Could not create thumbnail bitmap");
  std::memcpy(pixels, source, size);
  HRESULT code = live ? DwmSetIconicLivePreviewBitmap(hwnd, image, nullptr, 0)
                      : DwmSetIconicThumbnail(hwnd, image, 0);
  DeleteObject(image); // DWM owns its copy; never retain a GDI bitmap.
  return result(env, code);
}
extern "C" __declspec(dllexport) napi_value napi_register_module_v1(napi_env env, napi_value exports) {
  HMODULE runtime = GetModuleHandleW(nullptr);
#define RESOLVE(name) p_##name = reinterpret_cast<decltype(p_##name)>(GetProcAddress(runtime, #name)); if (!p_##name) return nullptr;
  API_LIST(RESOLVE)
  struct Method {const char* name; napi_callback callback;};
  for (const auto& method : {Method{"configure", configure}, Method{"invalidate", invalidate}, Method{"bitmap", bitmap},
                            Method{"toolbarMessage", toolbarMessage}, Method{"restoreToolbar", restoreToolbar}}) {
    napi_value function; p_napi_create_function(env, method.name, NAPI_AUTO_LENGTH, method.callback, nullptr, &function);
    p_napi_set_named_property(env, exports, method.name, function);
  }
  return exports;
}
