using System.Runtime.InteropServices;

internal record WindowsSession(int? State, int? Protocol)
{
    internal bool Disconnected => State == 4;
    internal bool Remote => Protocol == 2;
    internal static WindowsSession Read() => new(Query(8, false), Query(16, true));
    private static int? Query(int kind, bool shortValue)
    {
        IntPtr buffer = IntPtr.Zero;
        try
        {
            if (!WTSQuerySessionInformation(IntPtr.Zero, -1, kind, out buffer, out var bytes) || bytes < (shortValue ? 2 : 4)) return null;
            return shortValue ? (int)(ushort)Marshal.ReadInt16(buffer) : Marshal.ReadInt32(buffer);
        }
        catch { return null; }
        finally { if (buffer != IntPtr.Zero) WTSFreeMemory(buffer); }
    }
    [DllImport("wtsapi32.dll", EntryPoint = "WTSQuerySessionInformationW", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool WTSQuerySessionInformation(IntPtr server, int session, int infoClass, out IntPtr buffer, out int bytes);
    [DllImport("wtsapi32.dll")]
    private static extern void WTSFreeMemory(IntPtr buffer);
}

internal static class OutputStatus
{
    internal const int NotFound = unchecked((int)0x80070490);
    internal static string Missing(WindowsSession session, IEnumerable<int> failures)
    {
        var failure = failures.FirstOrDefault(code => code != NotFound);
        if (failure != 0) return failure == unchecked((int)0x80070005)
            ? "Windows 오디오 조회 권한 거부 (0x80070005)"
            : $"Windows 오디오 조회 실패 (0x{failure:X8})";
        if (session.Disconnected) return "Windows 세션 연결 끊김 · 원격 데스크톱을 다시 연결해 오디오 출력을 확인하세요.";
        if (session.Remote) return "원격 세션에 오디오 출력 없음 · 원격 데스크톱의 소리 재생 설정을 확인하세요.";
        return "이 Windows 세션에 기본 오디오 출력이 없습니다.";
    }
}
