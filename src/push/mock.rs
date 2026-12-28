use super::*;
use std::{
    io::{BufRead, BufReader, Write},
    net::TcpListener,
    time::Instant,
};

// A single local request, with time limits on both accept and read. Tests
// never need a real Bark key or access to a third-party service.
pub(crate) fn endpoint(
    status: u16,
    body: &'static str,
) -> (String, thread::JoinHandle<(String, Value)>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = thread::spawn(move || {
        listener.set_nonblocking(true).unwrap();
        let start = Instant::now();
        let (mut stream, _) = loop {
            match listener.accept() {
                Ok(pair) => break pair,
                Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {
                    assert!(
                        start.elapsed() < Duration::from_secs(8),
                        "push not received"
                    );
                    thread::sleep(Duration::from_millis(5));
                }
                Err(e) => panic!("{e}"),
            }
        };
        stream.set_nonblocking(false).unwrap();
        stream
            .set_read_timeout(Some(Duration::from_secs(5)))
            .unwrap();
        let mut reader = BufReader::new(&stream);
        let mut headers = String::new();
        while !headers.ends_with("\r\n\r\n") {
            assert_ne!(reader.read_line(&mut headers).unwrap(), 0);
        }
        let lower = headers.to_ascii_lowercase();
        assert!(lower.contains("content-type: application/json"));
        let len = lower
            .lines()
            .find_map(|l| l.strip_prefix("content-length: "))
            .unwrap();
        let mut payload = vec![0; len.parse::<usize>().unwrap()];
        reader.read_exact(&mut payload).unwrap();
        let location = if status == 307 {
            "Location: /redirect\r\n"
        } else {
            ""
        };
        write!(stream,
            "HTTP/1.1 {status} Test\r\nContent-Type: application/json\r\n{location}Content-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()).unwrap();
        (
            headers.lines().next().unwrap().to_owned(),
            serde_json::from_slice(&payload).unwrap(),
        )
    });
    (base, server)
}
