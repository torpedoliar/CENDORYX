// Port selection for the Cendoryx Server MSI's network dialog (pilot plan Task 8).
//
// The installer asks which ports the dashboard and the devices use. Before it moves on, the
// dialog runs CheckPorts: both ports must be numbers in 1-65535, differ from each other, and
// be free to bind on this machine. A port that Windows reserved for Hyper-V, WSL 2 or Docker
// (netsh int ipv4 show excludedportrange) fails to bind with WSAEACCES, a port another program
// listens on fails with WSAEADDRINUSE; both are reported in words, with a free port suggested.
// On a first install SuggestPorts replaces an unusable default before the dialog shows.
//
// Built with the .NET Framework compiler (C# 5) against WixToolset.Dtf.WindowsInstaller and
// packed by WixToolset.Dtf.MakeSfxCA; see deploy/windows/ca/build-ca.ps1.
using System;
using System.Collections.Generic;
using System.Globalization;
using System.Net;
using System.Net.Sockets;
using WixToolset.Dtf.WindowsInstaller;

namespace Cendoryx.Setup
{
    // PortProbe answers "can a server bind this TCP port on all IPv4 addresses right now".
    public interface IPortProbe
    {
        // Returns null when the port is free, otherwise the reason in words.
        string Problem(int port);
    }

    public sealed class SocketPortProbe : IPortProbe
    {
        public string Problem(int port)
        {
            // Listeners first, IPv4 and IPv6: a Go server (Cendoryx itself) listens on a dual-stack
            // [::] socket, which an IPv4 bind does not collide with.
            if (Listening(port)) return "is already used by another program";
            Socket s = new Socket(AddressFamily.InterNetwork, SocketType.Stream, ProtocolType.Tcp);
            try
            {
                // Exclusive: also fails when another program listens on one address only.
                s.ExclusiveAddressUse = true;
                s.Bind(new IPEndPoint(IPAddress.Any, port));
                return null;
            }
            catch (SocketException e)
            {
                // An exclusive bind over another program's wildcard listener also fails with
                // "access denied", so a listener decides between "in use" and "reserved".
                if (Listening(port))
                    return "is already used by another program";
                if (e.SocketErrorCode == SocketError.AccessDenied)
                    return "is reserved by Windows (Hyper-V, WSL or Docker)";
                if (e.SocketErrorCode == SocketError.AddressAlreadyInUse)
                    return "is already used by another program";
                return "cannot be used (" + e.SocketErrorCode + ")";
            }
            finally
            {
                s.Close();
            }
        }

        static bool Listening(int port)
        {
            foreach (IPEndPoint ep in System.Net.NetworkInformation.IPGlobalProperties.GetIPGlobalProperties().GetActiveTcpListeners())
                if (ep.Port == port) return true;
            return false;
        }
    }

    // PortRules holds the decisions; CustomActions only moves properties in and out.
    public static class PortRules
    {
        public const int DatabasePort = 54329;

        public static bool TryParsePort(string text, out int port)
        {
            port = 0;
            if (text == null) return false;
            text = text.Trim();
            if (!int.TryParse(text, NumberStyles.None, CultureInfo.InvariantCulture, out port)) return false;
            return port >= 1 && port <= 65535;
        }

        // Check returns null when the selection can be installed, otherwise one message that
        // names every problem. keepDashboard/keepAgent are the ports the installed version
        // already uses (an upgrade): its running service holds them, so they are not probed.
        public static string Check(string dashboardText, string agentText, string proxyText,
            int keepDashboard, int keepAgent, IPortProbe probe)
        {
            List<string> problems = new List<string>();
            int dashboard, agent;
            bool dOk = TryParsePort(dashboardText, out dashboard);
            bool aOk = TryParsePort(agentText, out agent);
            if (!dOk) problems.Add("Dashboard port must be a number from 1 to 65535.");
            if (!aOk) problems.Add("Device port must be a number from 1 to 65535.");
            if (dOk && aOk && dashboard == agent) problems.Add("Dashboard port and device port must differ.");
            if (dOk && dashboard == DatabasePort) problems.Add("Port " + DatabasePort + " is used by the Cendoryx database.");
            if (aOk && agent == DatabasePort && dashboard != agent) problems.Add("Port " + DatabasePort + " is used by the Cendoryx database.");
            if (dOk && dashboard != keepDashboard) AddProbe(problems, "Dashboard", dashboard, agent, probe);
            if (aOk && agent != keepAgent && agent != dashboard) AddProbe(problems, "Device", agent, dashboard, probe);
            string proxy = proxyText == null ? "" : proxyText.Trim();
            IPAddress ip;
            if (proxy.Length > 0 && !(IPAddress.TryParse(proxy, out ip) && ip.AddressFamily == AddressFamily.InterNetwork))
                problems.Add("Proxy address must be an IPv4 address such as 10.0.0.2, or empty.");
            return problems.Count == 0 ? null : string.Join("\r\n", problems.ToArray());
        }

        static void AddProbe(List<string> problems, string label, int port, int other, IPortProbe probe)
        {
            string why = probe.Problem(port);
            if (why == null) return;
            int free = Suggest(port, new int[] { other, DatabasePort }, probe);
            string hint = free > 0 ? " Port " + free + " is free." : "";
            problems.Add(label + " port " + port + " " + why + "." + hint);
        }

        // Suggest returns the first usable port among preferred + 1000*k, then from 10000 up.
        public static int Suggest(int preferred, int[] avoid, IPortProbe probe)
        {
            List<int> candidates = new List<int>();
            for (int k = 0; k <= 5; k++) candidates.Add(preferred + 1000 * k);
            for (int p = 10000; p < 10200; p++) candidates.Add(p);
            foreach (int p in candidates)
            {
                if (p < 1 || p > 65535 || Array.IndexOf(avoid, p) >= 0) continue;
                if (probe.Problem(p) == null) return p;
            }
            return 0;
        }
    }

    public static class CustomActions
    {
        static int Int(Session s, string name)
        {
            int v;
            return PortRules.TryParsePort(s[name], out v) ? v : 0;
        }

        // Runs from the network dialog's Next button. Sets CDX_PORTS_OK to 1 or 0 and
        // CDX_PORTS_ERROR to the message the error dialog shows.
        [CustomAction]
        public static ActionResult CheckPorts(Session session)
        {
            string error = PortRules.Check(session["DASHBOARDPORT"], session["AGENTPORT"], session["PROXYIP"],
                Int(session, "CDX_INSTALLED_DASHBOARDPORT"), Int(session, "CDX_INSTALLED_AGENTPORT"), new SocketPortProbe());
            session["CDX_PORTS_OK"] = error == null ? "1" : "0";
            session["CDX_PORTS_ERROR"] = error ?? "";
            session.Log("CheckPorts: dashboard=" + session["DASHBOARDPORT"] + " agent=" + session["AGENTPORT"] + " -> " + (error ?? "ok"));
            return ActionResult.Success;
        }

        // First install only: a default port that cannot be used is replaced by a free one, so
        // the dialog opens with values that work.
        [CustomAction]
        public static ActionResult SuggestPorts(Session session)
        {
            IPortProbe probe = new SocketPortProbe();
            int dashboard = Int(session, "DASHBOARDPORT");
            int agent = Int(session, "AGENTPORT");
            if (dashboard > 0 && probe.Problem(dashboard) != null)
            {
                int free = PortRules.Suggest(dashboard, new int[] { agent, PortRules.DatabasePort }, probe);
                if (free > 0) { session.Log("SuggestPorts: dashboard " + dashboard + " -> " + free); session["DASHBOARDPORT"] = free.ToString(CultureInfo.InvariantCulture); dashboard = free; }
            }
            if (agent > 0 && probe.Problem(agent) != null)
            {
                int free = PortRules.Suggest(agent, new int[] { dashboard, PortRules.DatabasePort }, probe);
                if (free > 0) { session.Log("SuggestPorts: agent " + agent + " -> " + free); session["AGENTPORT"] = free.ToString(CultureInfo.InvariantCulture); }
            }
            return ActionResult.Success;
        }
    }
}
