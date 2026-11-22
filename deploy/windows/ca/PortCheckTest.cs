// Tests for PortRules (deploy/windows/ca/build-ca.ps1 compiles and runs them before packing).
// A fake probe stands in for the machine; one case binds a real socket.
using System;
using System.Collections.Generic;
using System.Net;
using System.Net.Sockets;
using Cendoryx.Setup;

static class PortCheckTest
{
    sealed class FakeProbe : IPortProbe
    {
        public Dictionary<int, string> Taken = new Dictionary<int, string>();
        public List<int> Asked = new List<int>();
        public string Problem(int port) { Asked.Add(port); string w; return Taken.TryGetValue(port, out w) ? w : null; }
    }

    static int fails;
    static void Expect(string label, string actual, string expected)
    {
        bool ok = actual == expected;
        if (!ok) fails++;
        Console.WriteLine((ok ? "ok   " : "FAIL ") + label + (ok ? "" : "\r\n       got:  " + (actual ?? "<null>") + "\r\n       want: " + (expected ?? "<null>")));
    }

    static int Main()
    {
        FakeProbe free = new FakeProbe();
        Expect("free defaults pass", PortRules.Check("8080", "8443", "", 0, 0, free), null);
        Expect("proxy IPv4 accepted", PortRules.Check("8080", "8443", " 10.0.0.2 ", 0, 0, free), null);
        Expect("not a number", PortRules.Check("80a", "8443", "", 0, 0, free), "Dashboard port must be a number from 1 to 65535.");
        Expect("out of range", PortRules.Check("8080", "70000", "", 0, 0, free), "Device port must be a number from 1 to 65535.");
        Expect("zero", PortRules.Check("0", "8443", "", 0, 0, free), "Dashboard port must be a number from 1 to 65535.");
        Expect("same port twice", PortRules.Check("9000", "9000", "", 0, 0, free), "Dashboard port and device port must differ.");
        Expect("database port", PortRules.Check("54329", "8443", "", 0, 0, free), "Port 54329 is used by the Cendoryx database.");
        Expect("bad proxy", PortRules.Check("8080", "8443", "proxy.local", 0, 0, free), "Proxy address must be an IPv4 address such as 10.0.0.2, or empty.");

        FakeProbe reserved = new FakeProbe();
        reserved.Taken[8080] = "is reserved by Windows (Hyper-V, WSL or Docker)";
        reserved.Taken[8443] = "is already used by another program";
        Expect("reserved and in use, with free ports suggested", PortRules.Check("8080", "8443", "", 0, 0, reserved),
            "Dashboard port 8080 is reserved by Windows (Hyper-V, WSL or Docker). Port 9080 is free.\r\n" +
            "Device port 8443 is already used by another program. Port 9443 is free.");
        Expect("upgrade: the installed version's own ports are not probed", PortRules.Check("8080", "8443", "", 8080, 8443, reserved), null);

        FakeProbe crowded = new FakeProbe();
        for (int k = 0; k <= 5; k++) crowded.Taken[8080 + 1000 * k] = "x";
        Expect("suggestion falls back to 10000 and up", PortRules.Suggest(8080, new int[] { 10000 }, crowded).ToString(), "10001");

        // The real probe against a port this test holds.
        TcpListener l = new TcpListener(IPAddress.Loopback, 0);
        l.Start();
        int held = ((IPEndPoint)l.LocalEndpoint).Port;
        Expect("socket probe sees a port held on 127.0.0.1", new SocketPortProbe().Problem(held), "is already used by another program");
        l.Stop();
        Expect("socket probe sees it free again", new SocketPortProbe().Problem(held), null);
        // A server listening on all addresses (as Cendoryx and most servers do).
        TcpListener w = new TcpListener(IPAddress.Any, 0);
        w.Start();
        int wild = ((IPEndPoint)w.LocalEndpoint).Port;
        Expect("socket probe sees a port held on all addresses as in use, not reserved", new SocketPortProbe().Problem(wild), "is already used by another program");
        w.Stop();
        // A dual-stack IPv6 listener, which is how a Go server listens on 0.0.0.0.
        Socket d = new Socket(AddressFamily.InterNetworkV6, SocketType.Stream, ProtocolType.Tcp);
        d.DualMode = true;
        d.Bind(new IPEndPoint(IPAddress.IPv6Any, 0));
        d.Listen(1);
        int dual = ((IPEndPoint)d.LocalEndPoint).Port;
        Expect("socket probe sees a dual-stack [::] listener", new SocketPortProbe().Problem(dual), "is already used by another program");
        d.Close();

        Console.WriteLine("failures: " + fails);
        return fails;
    }
}
