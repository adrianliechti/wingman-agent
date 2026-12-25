package main

import "strconv"

// Keep ports decimal, including values with a leading zero.
type portNumber int

func (p *portNumber) String() string { return strconv.Itoa(int(*p)) }
func (p *portNumber) Get() any       { return int(*p) }
func (p *portNumber) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	*p = portNumber(n)
	return nil
}
