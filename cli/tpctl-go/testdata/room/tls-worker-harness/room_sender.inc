func RoomSender(t *testing.T) (func(string, string, string) (string, error), func() int32) {
	f := startSMTP(t, true, "retry-once")
	p := newFixtureProvider("localhost:"+f.port, f.roots)
	return func(id, subject, text string) (string, error) {
		req := smtpRequest("localhost", f.port, true)
		req.DeliveryID = id
		req.Recipient.Address = "room@local.invalid"
		req.Content.Title = subject
		req.Content.Text = text
		res, err := p.Send(context.Background(), req)
		if err==nil&&res.Outcome=="rejected"&&res.Error!=nil&&res.Error.Retryable{return "retry",nil};if err != nil || res.Outcome != "accepted" {
			return "", io.ErrUnexpectedEOF
		}
		return f.message(), nil
	}, func() int32 { return int32(f.dataCount.Load()) }
}
