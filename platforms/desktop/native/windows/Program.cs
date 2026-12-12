using System.Text;
using System.Text.Json;
using System.Security.Cryptography;
using NAudio.CoreAudioApi;
using NAudio.CoreAudioApi.Interfaces;
using NAudio.Wave;

Console.OutputEncoding = new UTF8Encoding(false);
var pids = args.SelectMany(a => a.Split(',')).Select(a => uint.TryParse(a, out var p) ? p : 0).Where(p => p > 0).ToHashSet();
var result = new Dictionary<string, object?> { ["platform"] = "windows", ["route"] = "unknown", ["route_verified"] = false };
NetworkCost.Read(result);
var devices = new List<MMDevice>();
var environment = WindowsSession.Read();
var diagnostic = args.Contains("--diagnostic");
var failures = new List<object>();
var matchingSessions = new List<object>();
var endpointCount = 0;
void Failure(string stage, Exception error) => failures.Add(new { stage, code = $"0x{error.HResult:X8}", type = error.GetType().Name });
try
{
    using var enumerator = new MMDeviceEnumerator();
    var active = new List<MMDevice>();
    var inactive = new List<MMDevice>();
    foreach (var device in enumerator.EnumerateAudioEndPoints(DataFlow.Render, DeviceState.Active))
    {
        devices.Add(device);
        endpointCount++;
        try
        {
            var sessions = device.AudioSessionManager.Sessions;
            for (var i = 0; i < sessions.Count; i++)
            {
                using var session = sessions[i];
                if (!pids.Contains(session.GetProcessID) || session.IsSystemSoundsSession) continue;
                if (diagnostic)
                {
                    float? peak = null;
                    try { peak = session.AudioMeterInformation.MasterPeakValue; } catch { }
                    matchingSessions.Add(new { pid = session.GetProcessID, state = session.State.ToString(), peak });
                }
                if (session.State == AudioSessionState.AudioSessionStateActive) active.Add(device);
                else if (session.State == AudioSessionState.AudioSessionStateInactive) inactive.Add(device);
            }
        }
        catch (Exception error) { Failure("sessions", error); }
    }
    var matched = (active.Count > 0 ? active : inactive).DistinctBy(d => d.ID).ToList();
    MMDevice? chosen = null;
    if (matched.Count == 1)
    {
        chosen = matched[0]; result["route_verified"] = true;
        result["route_status"] = active.Count > 0 ? "Music Core의 활성 WASAPI 세션" : "Music Core의 일시정지 WASAPI 세션";
    }
    else if (matched.Count > 1) result["route_status"] = "복수 출력 세션: 단일 경로 확인 불가";
    else
    {
        var defaultFailures = new List<int>();
        foreach(var role in new[]{Role.Multimedia,Role.Console})
        {
            try { chosen = enumerator.GetDefaultAudioEndpoint(DataFlow.Render, role); devices.Add(chosen); break; }
            catch (System.Runtime.InteropServices.COMException error) { defaultFailures.Add(error.HResult); Failure("default", error); }
        }
        result["route_status"] = chosen == null ? OutputStatus.Missing(environment, defaultFailures) : "Windows 기본 출력 · 앱의 재생 경로 확인 전";
    }
    if (chosen != null)
    {
        var remoteEndpoint = false;
        try { var factor = chosen.Properties[PropertyKeys.PKEY_AudioEndpoint_FormFactor].Value; remoteEndpoint = factor is uint u ? u == 0 : factor is int i && i == 0; }
        catch (Exception error) { Failure("form-factor", error); }
        if (remoteEndpoint) result["route_status"] += " · 원격 오디오 경로 (수신 기기 DAC 정보는 별도)";
        if (failures.Count > 0 && !(bool)result["route_verified"]!) result["route_status"] += " · 일부 세션 조회 실패";
        result["device_name"] = chosen.FriendlyName.Length <= 160 ? chosen.FriendlyName : chosen.FriendlyName[..160];
        if ((bool)result["route_verified"]!)
        {
            var id = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes("windows\n" + chosen.ID)))[..32].ToLowerInvariant();
            result["gain_output"] = new { id, name = result["device_name"] };
        }
        // User's shared-mode default format, separate from the engine's float mix format.
        var key = new PropertyKey(new Guid("f19f064d-082c-4e27-bc73-6882a1bb8e4c"), 0);
        try
        {
            if (chosen.Properties[key].Value is byte[] bytes && bytes.Length >= 16)
            {
                int tag = BitConverter.ToUInt16(bytes, 0), bits = BitConverter.ToUInt16(bytes, 14);
                if (tag == 65534 && bytes.Length >= 40)
                {
                    var valid = BitConverter.ToUInt16(bytes, 18);
                    if (valid > 0) bits = valid;
                    tag = BitConverter.ToUInt16(bytes, 24);
                }
                result["os_sample_rate"] = BitConverter.ToInt32(bytes, 4);
                result["os_channels"] = BitConverter.ToUInt16(bytes, 2);
                result["os_encoding"] = (tag == 3 ? "PCM float " : tag == 1 ? "PCM " : "형식 " + tag + " · ") + bits + " bit";
                result["os_format_source"] = remoteEndpoint ? "Windows 원격 오디오 설정" : "Windows 공유 모드 장치 설정";
            }
        }
        catch (Exception error) { Failure("device-format", error); result["os_format_source"] = "Windows 장치 설정 조회 불가"; }
        try
        {
            using var client = chosen.AudioClient;
            var mix = client.MixFormat;
            var isFloat = mix.Encoding == WaveFormatEncoding.IeeeFloat || mix is WaveFormatExtensible ext && ext.SubFormat == new Guid("00000003-0000-0010-8000-00aa00389b71");
            result["mix_sample_rate"] = mix.SampleRate;
            result["mix_encoding"] = (isFloat ? "PCM float " : "PCM ") + mix.BitsPerSample + " bit";
        }
        catch (Exception error) { Failure("mix-format", error); result["route_status"] += " · OS 믹서 형식 조회 불가"; }
        // Form factor or product names do not prove Bluetooth/USB transport. Leave unknown.
    }
}
catch (Exception error) { Failure("enumeration", error); result["route_verified"] = false; result["route_status"] = OutputStatus.Missing(environment, new[] {error.HResult}); }
finally { foreach (var device in devices) device.Dispose(); }
if(diagnostic) result["diagnostic"]=new { session_id=System.Diagnostics.Process.GetCurrentProcess().SessionId, connection_state=environment.State, protocol=environment.Protocol, enumerated_devices=endpointCount, matching_sessions=matchingSessions, failures };
Console.WriteLine(JsonSerializer.Serialize(result));
