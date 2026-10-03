using System.Runtime.InteropServices;

// Public NLM ABI. Cost classification follows Chromium's
// ConnectionCostFromNlmCost (124.0.6342.1); no browser connection-type guess.
internal static class NetworkCost
{
    [ComImport, Guid("DCB00008-570F-4A9B-8D69-199FDBA5723B"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface INetworkCostManager
    {
        void GetCost(out uint cost, IntPtr destination);
    }
    public static void Read(Dictionary<string, object?> result)
    {
        object? manager = null;
        result["network"] = "unknown";
        try
        {
            var type = Type.GetTypeFromCLSID(new Guid("DCB00C01-570F-4A9B-8D69-199FDBA5723B"), true)!;
            manager = Activator.CreateInstance(type)!;
            ((INetworkCostManager)manager).GetCost(out var cost, IntPtr.Zero);
            result["network"] = cost == 0 ? "unknown" : (cost & 1) != 0 ? "unmetered" : "metered";
            result["network_status"] = cost == 0 ? "Windows가 연결 비용을 아직 판정하지 못했습니다." : "Windows 네트워크 종량제 설정";
        }
        catch (Exception) { result["network_status"] = "Windows 네트워크 비용 조회 실패"; }
        finally { if (manager != null && Marshal.IsComObject(manager)) Marshal.ReleaseComObject(manager); }
    }
}
